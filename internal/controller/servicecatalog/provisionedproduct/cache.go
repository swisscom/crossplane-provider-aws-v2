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

package provisionedproduct

import (
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	svcsdk "github.com/aws/aws-sdk-go-v2/service/servicecatalog"
	svcsdktypes "github.com/aws/aws-sdk-go-v2/service/servicecatalog/types"
	"github.com/prometheus/client_golang/prometheus"

	svcapitypes "github.com/swisscom/crossplane-provider-aws-v2/apis/servicecatalog/v1alpha1"
)

const (
	// productTTL is how long a product looked up by name is reused. A
	// product replaced by one of the same name is noticed after at most
	// this time. With a poll interval of 10 minutes, every other poll reuses
	// it.
	productTTL = 15 * time.Minute
	// recordTTL and outputsTTL only remove entries that are no longer used:
	// completed records don't change, and the outputs change only with a
	// new successful provisioning record, which is a new key. Entries in use
	// are described again once a day.
	recordTTL  = 24 * time.Hour
	outputsTTL = 24 * time.Hour
	// tagUpdatesTTL is how long it is reused whether a product allows tag
	// updates. It is only looked up when tags differ, and changes when an
	// administrator changes the product's constraints.
	tagUpdatesTTL = time.Hour
)

// caches keep Service Catalog responses across reconciles of all
// provisioned products, as Service Catalog charges per API call. They are
// shared by the reconciles of the controller.
type caches struct {
	products *ttlCache[*svcsdk.DescribeProductOutput]
	records  *ttlCache[*svcsdktypes.RecordDetail]
	outputs  *ttlCache[[]svcsdktypes.RecordOutput]
	// tagUpdates says whether a product allows tag updates, by product
	// and launch path.
	tagUpdates *ttlCache[bool]
}

// cacheLookups counts the lookups of the caches, if the managed resource
// metrics of ProvisionedProduct are enabled.
var cacheLookups = prometheus.NewCounterVec(prometheus.CounterOpts{
	Namespace: "provider_aws",
	Subsystem: "servicecatalog",
	Name:      "cache_lookups_total",
	Help:      "Lookups of the Service Catalog response caches of ProvisionedProduct, by cache and result (hit or miss). A miss is followed by an AWS API request.",
}, []string{"cache", "result"})

// newCaches returns the caches. With lookups, every lookup is counted in it.
func newCaches(now func() time.Time, lookups *prometheus.CounterVec) *caches {
	return &caches{
		products:   newTTLCache[*svcsdk.DescribeProductOutput](productTTL, now, counter(lookups, "product")),
		records:    newTTLCache[*svcsdktypes.RecordDetail](recordTTL, now, counter(lookups, "record")),
		outputs:    newTTLCache[[]svcsdktypes.RecordOutput](outputsTTL, now, counter(lookups, "outputs")),
		tagUpdates: newTTLCache[bool](tagUpdatesTTL, now, counter(lookups, "tag_updates")),
	}
}

func counter(lookups *prometheus.CounterVec, cache string) func(hit bool) {
	if lookups == nil {
		return nil
	}
	hit, miss := lookups.WithLabelValues(cache, "hit"), lookups.WithLabelValues(cache, "miss")
	return func(h bool) {
		if h {
			hit.Inc()
		} else {
			miss.Inc()
		}
	}
}

// cacheScope returns the part of a cache key that identifies the AWS
// account, region and language of a managed resource: its provider config
// (a ProviderConfig is namespaced), region and accept language.
func cacheScope(cr *svcapitypes.ProvisionedProduct) string {
	pc := ""
	if ref := cr.GetProviderConfigReference(); ref != nil {
		pc = ref.Kind + "/" + ref.Name
		if ref.Kind != "ClusterProviderConfig" {
			pc = ref.Kind + "/" + cr.GetNamespace() + "/" + ref.Name
		}
	}
	return strings.Join([]string{pc, cr.Spec.ForProvider.Region, aws.ToString(cr.Spec.ForProvider.AcceptLanguage)}, "|")
}

// recordCompleted reports whether a record no longer changes.
func recordCompleted(r *svcsdktypes.RecordDetail) bool {
	return r != nil && (r.Status == svcsdktypes.RecordStatusSucceeded || r.Status == svcsdktypes.RecordStatusFailed)
}

// ttlCache is a map whose entries expire. It is safe for concurrent use.
type ttlCache[V any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	now     func() time.Time
	entries map[string]ttlEntry[V]
	// lookup, if set, is called with the result of every get.
	lookup func(hit bool)
}

type ttlEntry[V any] struct {
	value   V
	expires time.Time
}

func newTTLCache[V any](ttl time.Duration, now func() time.Time, lookup func(hit bool)) *ttlCache[V] {
	return &ttlCache[V]{ttl: ttl, now: now, entries: map[string]ttlEntry[V]{}, lookup: lookup}
}

func (c *ttlCache[V]) get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	hit := ok && c.now().Before(e.expires)
	if c.lookup != nil {
		c.lookup(hit)
	}
	if !hit {
		var zero V
		return zero, false
	}
	return e.value, true
}

// set adds an entry and removes expired ones.
func (c *ttlCache[V]) set(key string, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
	c.entries[key] = ttlEntry[V]{value: v, expires: now.Add(c.ttl)}
}
