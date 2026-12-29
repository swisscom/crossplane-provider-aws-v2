/*
Copyright 2026 The Crossplane Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package aws builds AWS SDK v2 configurations from ProviderConfigs.
package aws

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	metricsNamespace = "provider_aws"

	resultSuccess = "success"
	resultError   = "error"

	// MetricsAllKinds in the list of kinds enables the metrics of every
	// managed resource.
	MetricsAllKinds = "*"
)

var (
	apiCalls = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Name:      "api_calls_total",
		Help:      "AWS API requests, by AWS service, operation and result (success or the AWS error code). Every attempt counts, retries included.",
	}, []string{"service", "operation", "result"})

	mrAPICalls = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Name:      "managed_resource_api_calls_total",
		Help:      "AWS API requests made for a managed resource, by AWS service and operation. Every attempt counts, retries included.",
	}, []string{"group", "kind", "mr_namespace", "mr_name", "service", "operation"})

	mrReconciles = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Name:      "managed_resource_reconciles_total",
		Help:      "Reconciles of a managed resource that connected to AWS.",
	}, []string{"group", "kind", "mr_namespace", "mr_name"})
)

// Collectors returns the Prometheus collectors of the AWS API metrics, to be
// registered with the metrics registry of the manager.
func Collectors() []prometheus.Collector {
	return []prometheus.Collector{apiCalls, mrAPICalls, mrReconciles}
}

// managedResourceMetrics decides which managed resources have metrics of
// their own, and removes the series of resources that are gone.
var managedResourceMetrics = newResourceMetrics(nil, time.Now)

// EnableManagedResourceMetrics enables the managed resource metrics for the
// given kinds, each as <Kind>.<service> (e.g. ProvisionedProduct.servicecatalog,
// the API group without its suffix) or MetricsAllKinds. It is meant to be
// called once at start-up, before the controllers run.
func EnableManagedResourceMetrics(kinds []string) error {
	m := map[string]bool{}
	for _, k := range kinds {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if k != MetricsAllKinds && !strings.Contains(k, ".") {
			return fmt.Errorf("invalid kind %q: want <Kind>.<service>, e.g. ProvisionedProduct.servicecatalog, or %q", k, MetricsAllKinds)
		}
		m[k] = true
	}
	managedResourceMetrics = newResourceMetrics(m, time.Now)
	return nil
}

// RemoveStaleManagedResourceMetrics removes, every interval, the series of
// managed resources that haven't connected to AWS for staleAfter, i.e.
// that were deleted. Series of a resource that connects again later start
// from zero, which rate() and increase() handle as a counter reset. It runs
// until ctx is done.
func RemoveStaleManagedResourceMetrics(ctx context.Context, interval, staleAfter time.Duration) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			managedResourceMetrics.removeStale(staleAfter)
		}
	}
}

// ManagedResourceMetricsEnabled reports whether managed resources of the
// kind have metrics of their own, for controllers that add metrics of
// their kind (e.g. cache lookups).
func ManagedResourceMetricsEnabled(gvk schema.GroupVersionKind) bool {
	return managedResourceMetrics.enabled(gvk)
}

type resourceMetrics struct {
	kinds map[string]bool
	now   func() time.Time

	mu       sync.Mutex
	lastSeen map[resourceID]time.Time
}

type resourceID struct {
	group, kind, namespace, name string
}

func newResourceMetrics(kinds map[string]bool, now func() time.Time) *resourceMetrics {
	return &resourceMetrics{kinds: kinds, now: now, lastSeen: map[resourceID]time.Time{}}
}

func (r *resourceMetrics) enabled(gvk schema.GroupVersionKind) bool {
	if len(r.kinds) == 0 {
		return false
	}
	service, _, _ := strings.Cut(gvk.Group, ".")
	return r.kinds[MetricsAllKinds] || r.kinds[gvk.Kind+"."+service]
}

// connected counts a reconcile of a managed resource and returns the
// middleware that counts its AWS API requests, or nil if the kind has no
// managed resource metrics.
func (r *resourceMetrics) connected(kube client.Client, mg resource.Managed) func(*middleware.Stack) error {
	gvk, err := kube.GroupVersionKindFor(mg)
	if err != nil || !r.enabled(gvk) {
		return nil
	}
	id := resourceID{group: gvk.Group, kind: gvk.Kind, namespace: mg.GetNamespace(), name: mg.GetName()}
	r.mu.Lock()
	r.lastSeen[id] = r.now()
	r.mu.Unlock()
	mrReconciles.WithLabelValues(id.group, id.kind, id.namespace, id.name).Inc()
	return countRequests("recordManagedResourceRequest", func(service, operation string, _ error) {
		mrAPICalls.WithLabelValues(id.group, id.kind, id.namespace, id.name, service, operation).Inc()
	})
}

func (r *resourceMetrics) removeStale(staleAfter time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, seen := range r.lastSeen {
		if r.now().Sub(seen) < staleAfter {
			continue
		}
		labels := prometheus.Labels{"group": id.group, "kind": id.kind, "mr_namespace": id.namespace, "mr_name": id.name}
		mrAPICalls.DeletePartialMatch(labels)
		mrReconciles.Delete(labels)
		delete(r.lastSeen, id)
	}
}

// recordRequests counts every AWS API request in apiCalls.
var recordRequests = countRequests("recordRequest", func(service, operation string, err error) {
	apiCalls.WithLabelValues(service, operation, result(err)).Inc()
})

// countRequests returns a middleware that calls count for every request
// that the SDK sends. It is added at the end of the finalize step, after
// the retry middleware, so that every attempt is counted.
func countRequests(id string, count func(service, operation string, err error)) func(*middleware.Stack) error {
	m := middleware.FinalizeMiddlewareFunc(id, func(ctx context.Context, in middleware.FinalizeInput, next middleware.FinalizeHandler) (middleware.FinalizeOutput, middleware.Metadata, error) {
		out, md, err := next.HandleFinalize(ctx, in)
		count(serviceName(awsmiddleware.GetServiceID(ctx)), awsmiddleware.GetOperationName(ctx), err)
		return out, md, err
	})
	return func(s *middleware.Stack) error {
		return s.Finalize.Add(m, middleware.After)
	}
}

// serviceName turns an SDK service ID (Service Catalog, CloudWatch Logs)
// into the name of its SDK package (servicecatalog, cloudwatchlogs).
func serviceName(id string) string {
	return strings.ToLower(strings.ReplaceAll(id, " ", ""))
}

func result(err error) string {
	if err == nil {
		return resultSuccess
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) && apiErr.ErrorCode() != "" {
		return apiErr.ErrorCode()
	}
	return resultError
}
