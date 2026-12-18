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
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	svcsdktypes "github.com/aws/aws-sdk-go-v2/service/servicecatalog/types"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"

	svcapitypes "github.com/swisscom/crossplane-provider-aws-v2/apis/servicecatalog/v1alpha1"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// withNames uses the product and artifact names, so that every cached call
// is made.
func withNames(cr *svcapitypes.ProvisionedProduct) {
	cr.Spec.ForProvider.ProductID = nil
	cr.Spec.ForProvider.ProductName = aws.String("product")
	cr.Spec.ForProvider.ProvisioningArtifactID = nil
	cr.Spec.ForProvider.ProvisioningArtifactName = aws.String("v1")
	cr.Spec.ProviderConfigReference = &xpv2.ProviderConfigReference{Kind: "ProviderConfig", Name: "default"}
}

func completedRecord() *svcsdktypes.RecordDetail {
	r := recordWithTags("team", "a")
	r.Status = svcsdktypes.RecordStatusSucceeded
	return r
}

// observe runs one reconcile's Observe with the shared caches and returns
// the Service Catalog calls it made.
func observe(t *testing.T, c *caches, m mocks, cr *svcapitypes.ProvisionedProduct) map[string]int {
	t.Helper()
	before := map[string]int{}
	for op, calls := range m.sc.Calls {
		before[op] = len(calls)
	}
	h := newHooks(m.sc, m.cf)
	h.caches = c
	obs, err := h.external(nil).Observe(context.Background(), cr)
	if err != nil {
		t.Fatalf("Observe(...): %v", err)
	}
	if !obs.ResourceUpToDate {
		t.Fatalf("Observe(...): not up to date: %s", obs.Diff)
	}
	calls := map[string]int{}
	for op, c := range m.sc.Calls {
		if n := len(c) - before[op]; n > 0 {
			calls[op] = n
		}
	}
	return calls
}

func TestCachesAcrossReconciles(t *testing.T) {
	clk := &clock{t: time.Unix(0, 0)}
	c := newCaches(clk.now)
	m := mock(detail(), completedRecord(), "Size", "small")
	cr := provisionedProduct(withNames, withLastParams("Size", "small"), withTags("team", "a"))

	all := map[string]int{opDescribePP: 1, opDescribeProduct: 1, opDescribeRecord: 1, opGetOutputs: 1}
	if diff := cmp.Diff(all, observe(t, c, m, cr)); diff != "" {
		t.Errorf("first reconcile: -want, +got:\n%s", diff)
	}
	clk.t = clk.t.Add(10 * time.Minute)
	if diff := cmp.Diff(map[string]int{opDescribePP: 1}, observe(t, c, m, cr)); diff != "" {
		t.Errorf("after 10 minutes: -want, +got:\n%s", diff)
	}
	clk.t = clk.t.Add(6 * time.Minute)
	if diff := cmp.Diff(map[string]int{opDescribePP: 1, opDescribeProduct: 1}, observe(t, c, m, cr)); diff != "" {
		t.Errorf("after 16 minutes, the product expired: -want, +got:\n%s", diff)
	}
	if n := len(m.cf.Calls[opDescribeStacks]); n != 3 {
		t.Errorf("DescribeStacks called %d times, want 3 (not cached)", n)
	}
}

func TestCachesNewProvisioningRecord(t *testing.T) {
	c := newCaches((&clock{t: time.Unix(0, 0)}).now)
	cr := provisionedProduct(withNames, withLastParams("Size", "small"), withTags("team", "a"))
	observe(t, c, mock(detail(), completedRecord(), "Size", "small"), cr)

	m := mock(detail(func(d *svcsdktypes.ProvisionedProductDetail) {
		d.LastProvisioningRecordId = aws.String("rec-new")
		d.LastSuccessfulProvisioningRecordId = aws.String("rec-new")
	}), completedRecord(), "Size", "small")
	want := map[string]int{opDescribePP: 1, opDescribeRecord: 1, opGetOutputs: 1}
	if diff := cmp.Diff(want, observe(t, c, m, cr)); diff != "" {
		t.Errorf("-want, +got:\n%s", diff)
	}
}

func TestCachesNoInProgressRecords(t *testing.T) {
	c := newCaches((&clock{t: time.Unix(0, 0)}).now)
	r := completedRecord()
	r.Status = svcsdktypes.RecordStatusInProgress
	m := mock(detail(), r, "Size", "small")
	cr := provisionedProduct(withNames, withLastParams("Size", "small"), withTags("team", "a"))
	observe(t, c, m, cr)
	if got := observe(t, c, m, cr)[opDescribeRecord]; got != 1 {
		t.Errorf("DescribeRecord called %d times in the second reconcile, want 1", got)
	}
}

func TestCachesScopedByProviderConfig(t *testing.T) {
	c := newCaches((&clock{t: time.Unix(0, 0)}).now)
	m := mock(detail(), completedRecord(), "Size", "small")
	observe(t, c, m, provisionedProduct(withNames, withLastParams("Size", "small")))
	other := provisionedProduct(withNames, withLastParams("Size", "small"), func(cr *svcapitypes.ProvisionedProduct) {
		cr.Spec.ProviderConfigReference.Name = "other-account"
	})
	want := map[string]int{opDescribePP: 1, opDescribeProduct: 1, opGetOutputs: 1}
	if diff := cmp.Diff(want, observe(t, c, m, other)); diff != "" {
		t.Errorf("-want, +got:\n%s", diff)
	}
}
