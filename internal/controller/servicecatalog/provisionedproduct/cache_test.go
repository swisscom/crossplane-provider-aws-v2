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
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	svcsdk "github.com/aws/aws-sdk-go-v2/service/servicecatalog"
	svcsdktypes "github.com/aws/aws-sdk-go-v2/service/servicecatalog/types"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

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
	c := newCaches(clk.now, nil)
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
	c := newCaches((&clock{t: time.Unix(0, 0)}).now, nil)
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
	c := newCaches((&clock{t: time.Unix(0, 0)}).now, nil)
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
	c := newCaches((&clock{t: time.Unix(0, 0)}).now, nil)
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

func TestCachesRefetchProductOnUnknownName(t *testing.T) {
	c := newCaches((&clock{t: time.Unix(0, 0)}).now, nil)
	m := mock(detail(), completedRecord(), "Size", "small")
	cr := provisionedProduct(withNames, withLastParams("Size", "small"), withTags("team", "a"))
	observe(t, c, m, cr)

	// v3 is published after the product was cached.
	m.sc.MockDescribeProduct = func(context.Context, *svcsdk.DescribeProductInput) (*svcsdk.DescribeProductOutput, error) {
		return &svcsdk.DescribeProductOutput{
			ProductViewSummary:    &svcsdktypes.ProductViewSummary{Name: aws.String("product"), ProductId: aws.String(testProductID)},
			ProvisioningArtifacts: []svcsdktypes.ProvisioningArtifact{{Id: aws.String(testArtifactID), Name: aws.String("v1")}, {Id: aws.String("pa-v3"), Name: aws.String("v3")}},
		}, nil
	}
	for _, tc := range []struct {
		name, artifact string
		wantErr        bool
		wantCalls      int
	}{
		{name: "NewVersion", artifact: "v3", wantCalls: 1},
		{name: "UnknownVersion", artifact: "v9", wantErr: true, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cr.Spec.ForProvider.ProvisioningArtifactName = aws.String(tc.artifact)
			before := len(m.sc.Calls[opDescribeProduct])
			h := newHooks(m.sc, m.cf)
			h.caches = c
			obs, err := h.external(nil).Observe(context.Background(), cr)
			switch {
			case tc.wantErr && (err == nil || !strings.Contains(err.Error(), `"v9" not found`)):
				t.Errorf("Observe(...): %v, want not found error", err)
			case !tc.wantErr && err != nil:
				t.Errorf("Observe(...): %v", err)
			case !tc.wantErr && obs.ResourceUpToDate:
				t.Error("Observe(...): up to date, want a diff for the new version")
			}
			if n := len(m.sc.Calls[opDescribeProduct]) - before; n != tc.wantCalls {
				t.Errorf("DescribeProduct called %d times, want %d", n, tc.wantCalls)
			}
		})
	}
}

func TestCachesRefetchProductOnChangedID(t *testing.T) {
	c := newCaches((&clock{t: time.Unix(0, 0)}).now, nil)
	cr := provisionedProduct(withNames, withLastParams("Size", "small"), withTags("team", "a"))
	observe(t, c, mock(detail(), completedRecord(), "Size", "small"), cr)

	// v1 was deleted and created again under the same name, and the
	// provisioned product was updated to it. The cached product still has
	// the old ID of v1.
	m := mock(detail(func(d *svcsdktypes.ProvisionedProductDetail) {
		d.ProvisioningArtifactId = aws.String("pa-v1-new")
	}), completedRecord(), "Size", "small")
	m.sc.MockDescribeProduct = func(context.Context, *svcsdk.DescribeProductInput) (*svcsdk.DescribeProductOutput, error) {
		return &svcsdk.DescribeProductOutput{
			ProductViewSummary:    &svcsdktypes.ProductViewSummary{Name: aws.String("product"), ProductId: aws.String(testProductID)},
			ProvisioningArtifacts: []svcsdktypes.ProvisioningArtifact{{Id: aws.String("pa-v1-new"), Name: aws.String("v1")}},
		}, nil
	}
	if got := observe(t, c, m, cr)[opDescribeProduct]; got != 1 {
		t.Errorf("DescribeProduct called %d times, want 1 (refetch of the stale product)", got)
	}
	if got := observe(t, c, m, cr)[opDescribeProduct]; got != 0 {
		t.Errorf("DescribeProduct called %d times in the next reconcile, want 0 (cached)", got)
	}
}

func TestCachesTagUpdates(t *testing.T) {
	c := newCaches((&clock{t: time.Unix(0, 0)}).now, nil)
	cr := provisionedProduct(withNames, withLastParams("Size", "small"), withTags("team", "a"))
	r := completedRecord()
	r.RecordTags = append(r.RecordTags, svcsdktypes.RecordTag{Key: aws.String("old"), Value: aws.String("x")})
	m := mock(detail(), r, "Size", "small")
	m.sc.MockDescribeProvisioningParameters = usage("NOT_ALLOWED")
	for i, want := range []int{1, 0} {
		if got := observe(t, c, m, cr)["DescribeProvisioningParameters"]; got != want {
			t.Errorf("reconcile %d: DescribeProvisioningParameters called %d times, want %d", i+1, got, want)
		}
	}
}

func TestCachesLookupMetrics(t *testing.T) {
	lookups := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_lookups_total"}, []string{"cache", "result"})
	clk := &clock{t: time.Unix(0, 0)}
	c := newCaches(clk.now, lookups)
	m := mock(detail(), completedRecord(), "Size", "small")
	cr := provisionedProduct(withNames, withLastParams("Size", "small"), withTags("team", "a"))
	observe(t, c, m, cr)
	observe(t, c, m, cr)

	want := map[string]float64{
		"product/miss": 1, "product/hit": 1,
		"record/miss": 1, "record/hit": 1,
		"outputs/miss": 1, "outputs/hit": 1,
	}
	for k, v := range want {
		cache, result, _ := strings.Cut(k, "/")
		if got := testutil.ToFloat64(lookups.WithLabelValues(cache, result)); got != v {
			t.Errorf("lookups{cache=%q, result=%q} = %v, want %v", cache, result, got, v)
		}
	}
}
