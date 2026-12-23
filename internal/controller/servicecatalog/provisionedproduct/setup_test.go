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
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cfsdk "github.com/aws/aws-sdk-go-v2/service/cloudformation"
	cfsdktypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
	svcsdk "github.com/aws/aws-sdk-go-v2/service/servicecatalog"
	svcsdktypes "github.com/aws/aws-sdk-go-v2/service/servicecatalog/types"
	"github.com/aws/smithy-go"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	svcapitypes "github.com/swisscom/crossplane-provider-aws-v2/apis/servicecatalog/v1alpha1"
	"github.com/swisscom/crossplane-provider-aws-v2/internal/clients/servicecatalog/fake"
)

const (
	testName       = "example"
	testPPName     = "example-pp"
	testPPID       = "pp-1234"
	testProductID  = "prod-1234"
	testArtifactID = "pa-1234"
	testStackARN   = "arn:aws:cloudformation:eu-central-1:123456789012:stack/SC-123456789012-pp-1234/abc"
	testRecordID   = "rec-1234"

	opDescribePP      = "DescribeProvisionedProduct"
	opDescribeProduct = "DescribeProduct"
	opDescribeRecord  = "DescribeRecord"
	opGetOutputs      = "GetProvisionedProductOutputs"
	opDescribeStacks  = "DescribeStacks"
	opListLaunchPaths = "ListLaunchPaths"
)

func provisionedProduct(f ...func(*svcapitypes.ProvisionedProduct)) *svcapitypes.ProvisionedProduct {
	cr := &svcapitypes.ProvisionedProduct{ObjectMeta: metav1.ObjectMeta{Name: testName, Namespace: "ns"}}
	cr.SetGroupVersionKind(svcapitypes.ProvisionedProductGroupVersionKind)
	meta.SetExternalName(cr, testPPName)
	cr.Spec.ForProvider.Region = "eu-central-1"
	cr.Spec.ForProvider.ProductID = aws.String(testProductID)
	cr.Spec.ForProvider.ProvisioningArtifactID = aws.String(testArtifactID)
	cr.Spec.ForProvider.ProvisioningParameters = params("Size", "small")
	for _, fn := range f {
		fn(cr)
	}
	return cr
}

func params(kv ...string) []*svcapitypes.ProvisioningParameter {
	var out []*svcapitypes.ProvisioningParameter
	for i := 0; i < len(kv); i += 2 {
		out = append(out, &svcapitypes.ProvisioningParameter{Key: aws.String(kv[i]), Value: aws.String(kv[i+1])})
	}
	return out
}

func withLastParams(kv ...string) func(*svcapitypes.ProvisionedProduct) {
	return func(cr *svcapitypes.ProvisionedProduct) {
		cr.Status.AtProvider.LastProvisioningParameters = params(kv...)
	}
}

// detail returns the provisioned product as AWS describes it for
// provisionedProduct().
func detail(f ...func(*svcsdktypes.ProvisionedProductDetail)) *svcsdktypes.ProvisionedProductDetail {
	d := &svcsdktypes.ProvisionedProductDetail{
		Id:                                 aws.String(testPPID),
		Name:                               aws.String(testPPName),
		Arn:                                aws.String("arn:aws:servicecatalog:eu-central-1:123456789012:stack/" + testPPName + "/" + testPPID),
		CreatedTime:                        aws.Time(time.Unix(0, 0)),
		Status:                             svcsdktypes.ProvisionedProductStatusAvailable,
		ProductId:                          aws.String(testProductID),
		ProvisioningArtifactId:             aws.String(testArtifactID),
		LastRecordId:                       aws.String(testRecordID),
		LastProvisioningRecordId:           aws.String(testRecordID),
		LastSuccessfulProvisioningRecordId: aws.String(testRecordID),
		Type:                               aws.String("CFN_STACK"),
	}
	for _, fn := range f {
		fn(d)
	}
	return d
}

type mocks struct {
	sc *fake.MockClient
	cf *fake.MockCloudFormationClient
}

// mock returns clients that describe the given provisioned product, its
// last record, a CloudFormation stack output and a stack with the given
// parameters.
func mock(d *svcsdktypes.ProvisionedProductDetail, record *svcsdktypes.RecordDetail, stackParams ...string) mocks {
	var sp []cfsdktypes.Parameter
	for i := 0; i < len(stackParams); i += 2 {
		sp = append(sp, cfsdktypes.Parameter{ParameterKey: aws.String(stackParams[i]), ParameterValue: aws.String(stackParams[i+1])})
	}
	return mocks{
		sc: &fake.MockClient{
			MockDescribeProvisionedProduct: func(context.Context, *svcsdk.DescribeProvisionedProductInput) (*svcsdk.DescribeProvisionedProductOutput, error) {
				if d == nil {
					return nil, &smithy.GenericAPIError{Code: "ResourceNotFoundException"}
				}
				return &svcsdk.DescribeProvisionedProductOutput{ProvisionedProductDetail: d}, nil
			},
			MockDescribeRecord: func(context.Context, *svcsdk.DescribeRecordInput) (*svcsdk.DescribeRecordOutput, error) {
				return &svcsdk.DescribeRecordOutput{RecordDetail: record}, nil
			},
			MockGetProvisionedProductOutputs: func(context.Context, *svcsdk.GetProvisionedProductOutputsInput) (*svcsdk.GetProvisionedProductOutputsOutput, error) {
				return &svcsdk.GetProvisionedProductOutputsOutput{Outputs: []svcsdktypes.RecordOutput{
					{OutputKey: aws.String(outputStackARN), OutputValue: aws.String(testStackARN)},
					{OutputKey: aws.String("BucketName"), OutputValue: aws.String("bucket"), Description: aws.String("the bucket")},
				}}, nil
			},
			MockDescribeProduct: func(context.Context, *svcsdk.DescribeProductInput) (*svcsdk.DescribeProductOutput, error) {
				return &svcsdk.DescribeProductOutput{
					ProductViewSummary:    &svcsdktypes.ProductViewSummary{Name: aws.String("product"), ProductId: aws.String(testProductID)},
					ProvisioningArtifacts: []svcsdktypes.ProvisioningArtifact{{Id: aws.String("pa-other"), Name: aws.String("v2")}, {Id: aws.String(testArtifactID), Name: aws.String("v1")}},
				}, nil
			},
			MockListLaunchPaths: func(context.Context, *svcsdk.ListLaunchPathsInput) (*svcsdk.ListLaunchPathsOutput, error) {
				return &svcsdk.ListLaunchPathsOutput{LaunchPathSummaries: []svcsdktypes.LaunchPathSummary{{Id: aws.String("lp-only")}}}, nil
			},
		},
		cf: &fake.MockCloudFormationClient{
			MockDescribeStacks: func(context.Context, *cfsdk.DescribeStacksInput) (*cfsdk.DescribeStacksOutput, error) {
				return &cfsdk.DescribeStacksOutput{Stacks: []cfsdktypes.Stack{{Parameters: sp}}}, nil
			},
		},
	}
}

func (m mocks) external() *external {
	return newHooks(m.sc, m.cf).external(nil)
}

func withTags(kv ...string) func(*svcapitypes.ProvisionedProduct) {
	return func(cr *svcapitypes.ProvisionedProduct) {
		cr.Spec.ForProvider.Tags = []*svcapitypes.Tag{}
		for i := 0; i < len(kv); i += 2 {
			cr.Spec.ForProvider.Tags = append(cr.Spec.ForProvider.Tags, &svcapitypes.Tag{Key: aws.String(kv[i]), Value: aws.String(kv[i+1])})
		}
	}
}

func withTagsIgnore(keys ...string) func(*svcapitypes.ProvisionedProduct) {
	return func(cr *svcapitypes.ProvisionedProduct) {
		for _, k := range keys {
			cr.Spec.ForProvider.TagsIgnore = append(cr.Spec.ForProvider.TagsIgnore, svcapitypes.TagIgnoreRule{Key: k})
		}
	}
}

// recordWithTags returns the last provisioning record with the given tags.
func recordWithTags(kv ...string) *svcsdktypes.RecordDetail {
	r := record("UPDATE_PROVISIONED_PRODUCT")
	for i := 0; i < len(kv); i += 2 {
		r.RecordTags = append(r.RecordTags, svcsdktypes.RecordTag{Key: aws.String(kv[i]), Value: aws.String(kv[i+1])})
	}
	return r
}

func record(recordType string) *svcsdktypes.RecordDetail {
	return &svcsdktypes.RecordDetail{
		RecordId:               aws.String(testRecordID),
		RecordType:             aws.String(recordType),
		ProductId:              aws.String(testProductID),
		ProvisioningArtifactId: aws.String(testArtifactID),
	}
}

func TestObserve(t *testing.T) {
	type want struct {
		obs        managed.ExternalObservation
		reason     xpv2.ConditionReason
		lastParams []*svcapitypes.ProvisioningParameter
		calls      []string
	}
	upToDate := managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}
	differ := func(fields string) managed.ExternalObservation {
		return managed.ExternalObservation{ResourceExists: true, Diff: "spec.forProvider fields differ from the observed state: " + fields}
	}
	cases := map[string]struct {
		cr   *svcapitypes.ProvisionedProduct
		mock mocks
		want want
	}{
		"NotFound": {
			cr:   provisionedProduct(),
			mock: mock(nil, nil),
			want: want{obs: managed.ExternalObservation{}, calls: []string{opDescribePP}},
		},
		"AvailableUpToDate": {
			cr:   provisionedProduct(withLastParams("Size", "small")),
			mock: mock(detail(), nil, "Size", "small", "Other", "x"),
			want: want{
				obs: upToDate, reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opGetOutputs, opDescribeStacks},
			},
		},
		"AvailableTrimmedAndNoEchoValues": {
			cr: provisionedProduct(func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningParameters = params("Size", " small ", "Password", "secret")
			}),
			mock: mock(detail(), nil, "Size", "small", "Password", noEchoValue),
			want: want{
				obs: upToDate, reason: xpv2.ReasonAvailable, lastParams: params("Size", " small ", "Password", "secret"),
				calls: []string{opDescribePP, opGetOutputs, opDescribeStacks},
			},
		},
		"AvailableStackParameterDiffers": {
			cr:   provisionedProduct(withLastParams("Size", "small")),
			mock: mock(detail(), nil, "Size", "large"),
			want: want{
				obs: differ("provisioningParameters"), reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opGetOutputs, opDescribeStacks},
			},
		},
		"SpecChangedSinceLastRequest": {
			cr:   provisionedProduct(withLastParams("Size", "large")),
			mock: mock(detail(), nil, "Size", "large"),
			want: want{
				obs: differ("provisioningParameters"), reason: xpv2.ReasonAvailable, lastParams: params("Size", "large"),
				calls: []string{opDescribePP, opGetOutputs},
			},
		},
		"ArtifactChanged": {
			cr: provisionedProduct(withLastParams("Size", "small"), func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningArtifactID = aws.String("pa-other")
			}),
			mock: mock(detail(), nil, "Size", "small"),
			want: want{
				obs: differ("provisioningArtifactID"), reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opGetOutputs, opDescribeStacks},
			},
		},
		"NamesCompared": {
			cr: provisionedProduct(withLastParams("Size", "small"), func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProductID = nil
				cr.Spec.ForProvider.ProductName = aws.String("product")
				cr.Spec.ForProvider.ProvisioningArtifactID = nil
				cr.Spec.ForProvider.ProvisioningArtifactName = aws.String("v2")
			}),
			mock: mock(detail(), nil, "Size", "small"),
			want: want{
				obs: differ("provisioningArtifactName"), reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeProduct, opGetOutputs, opDescribeStacks},
			},
		},
		"ProductReplacedWithSameName": {
			cr: provisionedProduct(withLastParams("Size", "small"), func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProductID = nil
				cr.Spec.ForProvider.ProductName = aws.String("product")
				cr.Spec.ForProvider.ProvisioningArtifactID = nil
				cr.Spec.ForProvider.ProvisioningArtifactName = aws.String("v1")
			}),
			mock: func() mocks {
				m := mock(detail(), nil, "Size", "small")
				m.sc.MockDescribeProduct = func(context.Context, *svcsdk.DescribeProductInput) (*svcsdk.DescribeProductOutput, error) {
					return &svcsdk.DescribeProductOutput{
						ProductViewSummary:    &svcsdktypes.ProductViewSummary{Name: aws.String("product"), ProductId: aws.String("prod-new")},
						ProvisioningArtifacts: []svcsdktypes.ProvisioningArtifact{{Id: aws.String("pa-new"), Name: aws.String("v1")}},
					}, nil
				}
				return m
			}(),
			want: want{
				obs: differ("productName, provisioningArtifactName"), reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeProduct, opGetOutputs, opDescribeStacks},
			},
		},
		"NotACloudFormationStack": {
			cr: provisionedProduct(withLastParams("Size", "small")),
			mock: func() mocks {
				m := mock(detail(), nil)
				m.sc.MockGetProvisionedProductOutputs = nil
				return m
			}(),
			want: want{
				obs: upToDate, reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opGetOutputs},
			},
		},
		"TagsUpToDate": {
			cr:   provisionedProduct(withLastParams("Size", "small"), withTags("team", "a")),
			mock: mock(detail(), recordWithTags("team", "a", tagSetKey, "old", "aws:cloudformation:stack-name", "s"), "Size", "small"),
			want: want{
				obs: upToDate, reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord, opGetOutputs, opDescribeStacks},
			},
		},
		"TagOnlyInAWSDiffers": {
			cr:   provisionedProduct(withLastParams("Size", "small"), withTags("team", "a")),
			mock: mock(detail(), recordWithTags("team", "a", "other", "x"), "Size", "small"),
			want: want{
				obs: differ("tags"), reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord, opGetOutputs, opDescribeStacks},
			},
		},
		"MissingTagSetUpToDate": {
			cr:   provisionedProduct(withLastParams("Size", "small"), withTags("team", "a")),
			mock: mock(detail(), recordWithTags("team", "a"), "Size", "small"),
			want: want{
				obs: upToDate, reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord, opGetOutputs, opDescribeStacks},
			},
		},
		"TagsDiffer": {
			cr:   provisionedProduct(withLastParams("Size", "small"), withTags("team", "a", "env", "dev")),
			mock: mock(detail(), recordWithTags("team", "b"), "Size", "small"),
			want: want{
				obs: differ("tags"), reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord, opGetOutputs, opDescribeStacks},
			},
		},
		"IgnoredTagsDiffer": {
			cr:   provisionedProduct(withLastParams("Size", "small"), withTags("team", "a", "created-by", "me", "mdp:x", "1"), withTagsIgnore("created-by", "mdp:*")),
			mock: mock(detail(), recordWithTags("team", "a", "created-by", "other"), "Size", "small"),
			want: want{
				obs: upToDate, reason: xpv2.ReasonAvailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord, opGetOutputs, opDescribeStacks},
			},
		},
		"TaintedAfterFailedTagUpdateNotRepeated": {
			cr: provisionedProduct(withLastParams("Size", "small"), withTags("team", "b")),
			mock: mock(detail(func(d *svcsdktypes.ProvisionedProductDetail) {
				d.Status = svcsdktypes.ProvisionedProductStatusTainted
				d.LastProvisioningRecordId = aws.String("rec-failed")
			}), recordWithTags("team", "b"), "Size", "small"),
			want: want{
				obs: upToDate, reason: xpv2.ReasonUnavailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord, opGetOutputs},
			},
		},
		"TaintedAfterFailedUpdateNotRepeated": {
			cr: provisionedProduct(withLastParams("Size", "large"), func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningParameters = params("Size", "large")
				cr.Spec.ForProvider.ProvisioningArtifactID = aws.String("pa-new")
			}),
			mock: mock(detail(func(d *svcsdktypes.ProvisionedProductDetail) {
				d.Status = svcsdktypes.ProvisionedProductStatusTainted
				d.StatusMessage = aws.String("rolled back")
			}), func() *svcsdktypes.RecordDetail {
				r := record("UPDATE_PROVISIONED_PRODUCT")
				r.ProvisioningArtifactId = aws.String("pa-new")
				return r
			}(), "Size", "small"),
			want: want{
				obs: upToDate, reason: xpv2.ReasonUnavailable, lastParams: params("Size", "large"),
				calls: []string{opDescribePP, opDescribeRecord, opGetOutputs},
			},
		},
		"ErrorAfterCreateRecordsSpec": {
			cr: provisionedProduct(),
			mock: mock(detail(func(d *svcsdktypes.ProvisionedProductDetail) {
				d.Status = svcsdktypes.ProvisionedProductStatusError
				d.LastSuccessfulProvisioningRecordId = nil
			}), record(recordTypeProvision)),
			want: want{
				obs: upToDate, reason: xpv2.ReasonUnavailable, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord},
			},
		},
		"UnderChangeCreating": {
			cr: provisionedProduct(func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningParameters = params("Size", "large")
			}, withLastParams("Size", "small")),
			mock: mock(detail(func(d *svcsdktypes.ProvisionedProductDetail) {
				d.Status = svcsdktypes.ProvisionedProductStatusUnderChange
				d.LastSuccessfulProvisioningRecordId = nil
			}), record(recordTypeProvision)),
			want: want{
				obs: upToDate, reason: xpv2.ReasonCreating, lastParams: params("Size", "small"),
				calls: []string{opDescribePP, opDescribeRecord},
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			obs, err := tc.mock.external().Observe(context.Background(), tc.cr)
			if err != nil {
				t.Fatalf("Observe(...): %v", err)
			}
			if diff := cmp.Diff(tc.want.obs, obs); diff != "" {
				t.Errorf("Observe(...): -want, +got:\n%s", diff)
			}
			in := tc.mock.sc.Calls[opDescribePP][0].(*svcsdk.DescribeProvisionedProductInput) //nolint:forcetypeassert // recorded by the mock
			if got := aws.ToString(in.Name); got != testPPName {
				t.Errorf("Name = %q, want %q", got, testPPName)
			}
			var calls []string
			for _, op := range []string{opDescribePP, opDescribeProduct, opDescribeRecord, opGetOutputs} {
				if len(tc.mock.sc.Calls[op]) > 0 {
					calls = append(calls, op)
				}
			}
			if len(tc.mock.cf.Calls[opDescribeStacks]) > 0 {
				calls = append(calls, opDescribeStacks)
			}
			if diff := cmp.Diff(tc.want.calls, calls); diff != "" {
				t.Errorf("AWS calls: -want, +got:\n%s", diff)
			}
			if !obs.ResourceExists {
				return
			}
			if got := tc.cr.GetCondition(xpv2.TypeReady).Reason; got != tc.want.reason {
				t.Errorf("Ready reason = %q, want %q", got, tc.want.reason)
			}
			if diff := cmp.Diff(tc.want.lastParams, tc.cr.Status.AtProvider.LastProvisioningParameters); diff != "" {
				t.Errorf("status.atProvider.lastProvisioningParameters: -want, +got:\n%s", diff)
			}
			if got := aws.ToString(tc.cr.Status.AtProvider.ID); got != testPPID {
				t.Errorf("status.atProvider.id = %q, want %q", got, testPPID)
			}
		})
	}
}

func TestObserveNamesNotFound(t *testing.T) {
	cases := map[string]func(*svcapitypes.ProvisionedProduct){
		"Product": func(cr *svcapitypes.ProvisionedProduct) {
			cr.Spec.ForProvider.ProductID = nil
			cr.Spec.ForProvider.ProductName = aws.String("missing")
		},
		"Artifact": func(cr *svcapitypes.ProvisionedProduct) {
			cr.Spec.ForProvider.ProvisioningArtifactID = nil
			cr.Spec.ForProvider.ProvisioningArtifactName = aws.String("missing")
		},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			m := mock(detail(), nil, "Size", "small")
			m.sc.MockDescribeProduct = func(context.Context, *svcsdk.DescribeProductInput) (*svcsdk.DescribeProductOutput, error) {
				return &svcsdk.DescribeProductOutput{}, nil
			}
			cr := provisionedProduct(f)
			if _, err := m.external().Observe(context.Background(), cr); err == nil || !strings.Contains(err.Error(), `"missing" not found`) {
				t.Errorf("Observe(...): %v, want not found error", err)
			}
			in := m.sc.Calls[opDescribeProduct][0].(*svcsdk.DescribeProductInput) //nolint:forcetypeassert // recorded by the mock
			if diff := cmp.Diff(cr.Spec.ForProvider.ProductName, in.Name); diff != "" {
				t.Errorf("DescribeProduct Name: -want, +got:\n%s", diff)
			}
			if diff := cmp.Diff(cr.Spec.ForProvider.ProductID, in.Id); diff != "" {
				t.Errorf("DescribeProduct Id: -want, +got:\n%s", diff)
			}
		})
	}
}

func TestMutuallyExclusive(t *testing.T) {
	cases := map[string]struct {
		f    func(*svcapitypes.ProvisionedProduct)
		want string
	}{
		"Product": {
			f:    func(cr *svcapitypes.ProvisionedProduct) { cr.Spec.ForProvider.ProductName = aws.String("product") },
			want: errProductExclusive,
		},
		"Artifact": {
			f: func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningArtifactName = aws.String("v1")
			},
			want: errArtifactExclusive,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := mock(detail(), nil, "Size", "small")
			if _, err := m.external().Observe(context.Background(), provisionedProduct(tc.f)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Observe(...): %v, want %q", err, tc.want)
			}
			if _, err := m.external().Create(context.Background(), provisionedProduct(tc.f)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Create(...): %v, want %q", err, tc.want)
			}
			for _, op := range []string{opDescribeProduct, "ProvisionProduct"} {
				if n := len(m.sc.Calls[op]); n != 0 {
					t.Errorf("%s called %d times, want 0", op, n)
				}
			}
		})
	}
}

func TestObserveOutputs(t *testing.T) {
	cr := provisionedProduct()
	if _, err := mock(detail(), nil, "Size", "small").external().Observe(context.Background(), cr); err != nil {
		t.Fatalf("Observe(...): %v", err)
	}
	want := map[string]*svcapitypes.ProvisionedProductOutput{
		outputStackARN: {OutputValue: aws.String(testStackARN)},
		"BucketName":   {OutputValue: aws.String("bucket"), Description: aws.String("the bucket")},
	}
	if diff := cmp.Diff(want, cr.Status.AtProvider.Outputs); diff != "" {
		t.Errorf("status.atProvider.outputs: -want, +got:\n%s", diff)
	}
}

func TestObserveKeepsLastParametersOnError(t *testing.T) {
	cr := provisionedProduct(withLastParams("Size", "small"))
	m := mock(detail(), nil)
	m.cf.MockDescribeStacks = func(context.Context, *cfsdk.DescribeStacksInput) (*cfsdk.DescribeStacksOutput, error) {
		return nil, errors.New("boom")
	}
	if _, err := m.external().Observe(context.Background(), cr); err == nil {
		t.Fatal("Observe(...): want error")
	}
	if diff := cmp.Diff(params("Size", "small"), cr.Status.AtProvider.LastProvisioningParameters); diff != "" {
		t.Errorf("status.atProvider.lastProvisioningParameters: -want, +got:\n%s", diff)
	}
}

func TestCreate(t *testing.T) {
	m := mock(nil, nil)
	if _, err := m.external().Create(context.Background(), provisionedProduct()); err != nil {
		t.Fatalf("Create(...): %v", err)
	}
	in := m.sc.Calls["ProvisionProduct"][0].(*svcsdk.ProvisionProductInput) //nolint:forcetypeassert // recorded by the mock
	if got := aws.ToString(in.ProvisionedProductName); got != testPPName {
		t.Errorf("ProvisionedProductName = %q, want %q", got, testPPName)
	}
	if aws.ToString(in.ProvisionToken) == "" {
		t.Error("ProvisionToken is empty")
	}
	if got := aws.ToString(in.ProvisioningArtifactId); got != testArtifactID {
		t.Errorf("ProvisioningArtifactId = %q, want %q", got, testArtifactID)
	}
}

func TestUpdate(t *testing.T) {
	cases := map[string]struct {
		err        error
		lastParams []*svcapitypes.ProvisioningParameter
	}{
		"Success": {lastParams: params("Size", "large")},
		"Failure": {err: errors.New("boom"), lastParams: params("Size", "small")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cr := provisionedProduct(withLastParams("Size", "small"), func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningParameters = params("Size", "large")
			})
			m := mock(nil, nil)
			m.sc.MockUpdateProvisionedProduct = func(context.Context, *svcsdk.UpdateProvisionedProductInput) (*svcsdk.UpdateProvisionedProductOutput, error) {
				return &svcsdk.UpdateProvisionedProductOutput{}, tc.err
			}
			_, err := m.external().Update(context.Background(), cr)
			if (err != nil) != (tc.err != nil) {
				t.Fatalf("Update(...): %v, want error %v", err, tc.err)
			}
			in := m.sc.Calls["UpdateProvisionedProduct"][0].(*svcsdk.UpdateProvisionedProductInput) //nolint:forcetypeassert // recorded by the mock
			if got := aws.ToString(in.ProvisionedProductName); got != testPPName {
				t.Errorf("ProvisionedProductName = %q, want %q", got, testPPName)
			}
			if aws.ToString(in.UpdateToken) == "" {
				t.Error("UpdateToken is empty")
			}
			if diff := cmp.Diff(tc.lastParams, cr.Status.AtProvider.LastProvisioningParameters); diff != "" {
				t.Errorf("status.atProvider.lastProvisioningParameters: -want, +got:\n%s", diff)
			}
		})
	}
}

func TestUpdateKeepsOmittedParameters(t *testing.T) {
	cases := map[string]struct {
		f         func(*svcapitypes.ProvisionedProduct)
		newParams []string
		want      []svcsdktypes.UpdateProvisioningParameter
		describe  bool
	}{
		"SameVersion": {
			f: func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningParameters = params("Size", "large")
			},
			want: []svcsdktypes.UpdateProvisioningParameter{
				{Key: aws.String("Size"), Value: aws.String("large")},
				{Key: aws.String("Other"), UsePreviousValue: true},
				{Key: aws.String("Removed"), UsePreviousValue: true},
			},
		},
		"NewVersionWithoutParameter": {
			f: func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningArtifactID = aws.String("pa-new")
			},
			newParams: []string{"Size", "Other"},
			want: []svcsdktypes.UpdateProvisioningParameter{
				{Key: aws.String("Size"), Value: aws.String("small")},
				{Key: aws.String("Other"), UsePreviousValue: true},
			},
			describe: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cr := provisionedProduct(withLastParams("Size", "small"), tc.f)
			m := mock(detail(), nil, "Size", "small", "Other", "x", "Removed", "y")
			m.sc.MockDescribeProvisioningParameters = func(_ context.Context, in *svcsdk.DescribeProvisioningParametersInput) (*svcsdk.DescribeProvisioningParametersOutput, error) {
				if got := aws.ToString(in.ProvisioningArtifactId); got != "pa-new" {
					t.Errorf("DescribeProvisioningParameters ProvisioningArtifactId = %q, want pa-new", got)
				}
				out := &svcsdk.DescribeProvisioningParametersOutput{}
				for _, k := range tc.newParams {
					out.ProvisioningArtifactParameters = append(out.ProvisioningArtifactParameters, svcsdktypes.ProvisioningArtifactParameter{ParameterKey: aws.String(k)})
				}
				return out, nil
			}
			e := m.external()
			obs, err := e.Observe(context.Background(), cr)
			if err != nil {
				t.Fatalf("Observe(...): %v", err)
			}
			if obs.ResourceUpToDate {
				t.Fatal("Observe(...): up to date, want a diff")
			}
			if _, err := e.Update(context.Background(), cr); err != nil {
				t.Fatalf("Update(...): %v", err)
			}
			in := m.sc.Calls["UpdateProvisionedProduct"][0].(*svcsdk.UpdateProvisionedProductInput) //nolint:forcetypeassert // recorded by the mock
			if diff := cmp.Diff(tc.want, in.ProvisioningParameters, cmpopts.IgnoreUnexported(svcsdktypes.UpdateProvisioningParameter{})); diff != "" {
				t.Errorf("ProvisioningParameters: -want, +got:\n%s", diff)
			}
			if got := len(m.sc.Calls["DescribeProvisioningParameters"]) > 0; got != tc.describe {
				t.Errorf("DescribeProvisioningParameters called: %t, want %t", got, tc.describe)
			}
			if n := len(m.cf.Calls[opDescribeStacks]); n != 1 {
				t.Errorf("DescribeStacks called %d times, want 1 (cached)", n)
			}
		})
	}
}

func TestUpdateLaunchPath(t *testing.T) {
	recordFor := func(productID string) *svcsdktypes.RecordDetail {
		return &svcsdktypes.RecordDetail{ProductId: aws.String(productID), PathId: aws.String("lp-record")}
	}
	cases := map[string]struct {
		f        func(*svcapitypes.ProvisionedProduct)
		record   *svcsdktypes.RecordDetail
		paths    []string
		wantID   string
		wantName string
		wantList bool
		wantErr  string
	}{
		"Spec": {
			f:        func(cr *svcapitypes.ProvisionedProduct) { cr.Spec.ForProvider.PathName = aws.String("path") },
			record:   recordFor(testProductID),
			wantName: "path",
		},
		"LastRecord": {
			record: recordFor(testProductID),
			wantID: "lp-record",
		},
		"LastRecordOfOtherProduct": {
			record:   recordFor("prod-other"),
			paths:    []string{"lp-only"},
			wantID:   "lp-only",
			wantList: true,
		},
		"OnlyPath": {
			paths:    []string{"lp-only"},
			wantID:   "lp-only",
			wantList: true,
		},
		"SeveralPaths": {
			paths:    []string{"lp-1", "lp-2"},
			wantList: true,
			wantErr:  "set pathID or pathName",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cr := provisionedProduct(withLastParams("Size", "small"), func(cr *svcapitypes.ProvisionedProduct) {
				cr.Spec.ForProvider.ProvisioningArtifactID = aws.String("pa-new")
			})
			if tc.f != nil {
				tc.f(cr)
			}
			m := mock(detail(), tc.record, "Size", "small", "Other", "x")
			m.sc.MockListLaunchPaths = func(context.Context, *svcsdk.ListLaunchPathsInput) (*svcsdk.ListLaunchPathsOutput, error) {
				out := &svcsdk.ListLaunchPathsOutput{}
				for _, id := range tc.paths {
					out.LaunchPathSummaries = append(out.LaunchPathSummaries, svcsdktypes.LaunchPathSummary{Id: aws.String(id)})
				}
				return out, nil
			}
			m.sc.MockDescribeProvisioningParameters = func(_ context.Context, in *svcsdk.DescribeProvisioningParametersInput) (*svcsdk.DescribeProvisioningParametersOutput, error) {
				// Like AWS, which doesn't choose a path for this operation.
				if in.PathId == nil && in.PathName == nil {
					return nil, &smithy.GenericAPIError{Code: "InvalidParametersException", Message: "Either Path Id or Path Name needs to be specified"}
				}
				if aws.ToString(in.PathId) != tc.wantID || aws.ToString(in.PathName) != tc.wantName {
					t.Errorf("DescribeProvisioningParameters path = (%q, %q), want (%q, %q)", aws.ToString(in.PathId), aws.ToString(in.PathName), tc.wantID, tc.wantName)
				}
				return &svcsdk.DescribeProvisioningParametersOutput{ProvisioningArtifactParameters: []svcsdktypes.ProvisioningArtifactParameter{
					{ParameterKey: aws.String("Size")}, {ParameterKey: aws.String("Other")},
				}}, nil
			}
			e := m.external()
			if _, err := e.Observe(context.Background(), cr); err != nil {
				t.Fatalf("Observe(...): %v", err)
			}
			_, err := e.Update(context.Background(), cr)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("Update(...): %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Errorf("Update(...): %v, want error containing %q", err, tc.wantErr)
			}
			if got := len(m.sc.Calls[opListLaunchPaths]) > 0; got != tc.wantList {
				t.Errorf("ListLaunchPaths called: %t, want %t", got, tc.wantList)
			}
		})
	}
}

func TestUpdateTags(t *testing.T) {
	tag := func(k, v string) svcsdktypes.Tag { return svcsdktypes.Tag{Key: aws.String(k), Value: aws.String(v)} }
	set := func(kv ...string) string {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return tagSetHash(m)
	}
	cases := map[string]struct {
		cr       *svcapitypes.ProvisionedProduct
		observed *svcsdktypes.RecordDetail
		want     []svcsdktypes.Tag
	}{
		// Without the tag-set tag and with unchanged tags, AWS sees no tag
		// change, so that parameter updates work without the constraint.
		"UnchangedWithoutTagSet": {
			cr:       provisionedProduct(withTags("team", "a")),
			observed: recordWithTags("team", "a", "aws:cloudformation:stack-name", "s"),
			want:     []svcsdktypes.Tag{tag("team", "a")},
		},
		"UnchangedWithTagSet": {
			cr:       provisionedProduct(withTags("team", "a")),
			observed: recordWithTags("team", "a", tagSetKey, set("team", "a")),
			want:     []svcsdktypes.Tag{tag(tagSetKey, set("team", "a")), tag("team", "a")},
		},
		"Removed": {
			cr:       provisionedProduct(withTags("team", "a")),
			observed: recordWithTags("team", "a", "owner", "x", tagSetKey, "old"),
			want:     []svcsdktypes.Tag{tag(tagSetKey, set("team", "a")), tag("team", "a")},
		},
		"IgnoredKeepTheirValues": {
			cr:       provisionedProduct(withTags("team", "a", "created-by", "me"), withTagsIgnore("created-by", "mdp:*")),
			observed: recordWithTags("team", "a", "created-by", "other", "mdp:x", "1", "owner", "y"),
			want:     []svcsdktypes.Tag{tag(tagSetKey, set("team", "a")), tag("created-by", "other"), tag("mdp:x", "1"), tag("team", "a")},
		},
		"EmptyListRemovesAll": {
			cr:       provisionedProduct(withTags()),
			observed: recordWithTags("team", "a"),
			want:     []svcsdktypes.Tag{tag(tagSetKey, set())},
		},
		"EmptyListUnchanged": {
			cr:       provisionedProduct(withTags()),
			observed: recordWithTags(),
		},
		"AllIgnored": {
			cr:       provisionedProduct(withTags("created-by", "me"), withTagsIgnore("created-by")),
			observed: recordWithTags(),
		},
		"NotManaged": {
			cr:       provisionedProduct(),
			observed: recordWithTags("team", "a"),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			withLastParams("Size", "small")(tc.cr)
			m := mock(detail(), tc.observed, "Size", "small")
			e := m.external()
			if _, err := e.Observe(context.Background(), tc.cr); err != nil {
				t.Fatalf("Observe(...): %v", err)
			}
			if _, err := e.Update(context.Background(), tc.cr); err != nil {
				t.Fatalf("Update(...): %v", err)
			}
			in := m.sc.Calls["UpdateProvisionedProduct"][0].(*svcsdk.UpdateProvisionedProductInput) //nolint:forcetypeassert // recorded by the mock
			if diff := cmp.Diff(tc.want, in.Tags, cmpopts.IgnoreUnexported(svcsdktypes.Tag{})); diff != "" {
				t.Errorf("Tags: -want, +got:\n%s", diff)
			}
			if tc.want == nil && in.Tags != nil {
				t.Error("Tags is an empty list, want nil")
			}
		})
	}
}

func TestCreateTagSet(t *testing.T) {
	m := mock(nil, nil)
	cr := provisionedProduct(withTags("team", "a", "created-by", "me", tagSetKey, "mine"), withTagsIgnore("created-by"))
	if _, err := m.external().Create(context.Background(), cr); err != nil {
		t.Fatalf("Create(...): %v", err)
	}
	in := m.sc.Calls["ProvisionProduct"][0].(*svcsdk.ProvisionProductInput) //nolint:forcetypeassert // recorded by the mock
	want := []svcsdktypes.Tag{
		{Key: aws.String("team"), Value: aws.String("a")},
		{Key: aws.String("created-by"), Value: aws.String("me")},
		{Key: aws.String(tagSetKey), Value: aws.String(tagSetHash(map[string]string{"team": "a"}))},
	}
	if diff := cmp.Diff(want, in.Tags, cmpopts.IgnoreUnexported(svcsdktypes.Tag{})); diff != "" {
		t.Errorf("Tags: -want, +got:\n%s", diff)
	}
}

func TestDelete(t *testing.T) {
	cases := map[string]struct {
		status     svcsdktypes.ProvisionedProductStatus
		terminated bool
	}{
		"Available":   {status: svcsdktypes.ProvisionedProductStatusAvailable, terminated: true},
		"Error":       {status: svcsdktypes.ProvisionedProductStatusError, terminated: true},
		"UnderChange": {status: svcsdktypes.ProvisionedProductStatusUnderChange},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cr := provisionedProduct(func(cr *svcapitypes.ProvisionedProduct) {
				cr.Status.AtProvider.Status = aws.String(string(tc.status))
			})
			m := mock(nil, nil)
			if _, err := m.external().Delete(context.Background(), cr); err != nil {
				t.Fatalf("Delete(...): %v", err)
			}
			calls := m.sc.Calls["TerminateProvisionedProduct"]
			if got := len(calls) == 1; got != tc.terminated {
				t.Fatalf("TerminateProvisionedProduct called: %t, want %t", got, tc.terminated)
			}
			if !tc.terminated {
				return
			}
			in := calls[0].(*svcsdk.TerminateProvisionedProductInput) //nolint:forcetypeassert // recorded by the mock
			if got := aws.ToString(in.ProvisionedProductName); got != testPPName {
				t.Errorf("ProvisionedProductName = %q, want %q", got, testPPName)
			}
			if aws.ToString(in.TerminateToken) == "" {
				t.Error("TerminateToken is empty")
			}
		})
	}
}

func TestObserveKeepsStatusOnError(t *testing.T) {
	m := mock(detail(), nil, "Size", "small")
	m.sc.MockDescribeProduct = func(context.Context, *svcsdk.DescribeProductInput) (*svcsdk.DescribeProductOutput, error) {
		return nil, &smithy.GenericAPIError{Code: "InvalidParametersException", Message: "Multiple products with name product found"}
	}
	outputs := map[string]*svcapitypes.ProvisionedProductOutput{"BucketName": {OutputValue: aws.String("bucket")}}
	cr := provisionedProduct(withLastParams("Size", "small"), func(cr *svcapitypes.ProvisionedProduct) {
		cr.Spec.ForProvider.ProductID = nil
		cr.Spec.ForProvider.ProductName = aws.String("product")
		cr.Status.AtProvider.Outputs = outputs
	})
	if _, err := m.external().Observe(context.Background(), cr); err == nil {
		t.Fatal("Observe(...): no error, want the DescribeProduct error")
	}
	want := svcapitypes.CustomProvisionedProductObservation{
		ProductID:                  aws.String(testProductID),
		ProvisioningArtifactID:     aws.String(testArtifactID),
		LastProvisioningParameters: params("Size", "small"),
		Outputs:                    outputs,
	}
	got := cr.Status.AtProvider.CustomProvisionedProductObservation
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("status.atProvider after a failed Observe: -want, +got:\n%s", diff)
	}
}

func usage(tagUpdates string) func(context.Context, *svcsdk.DescribeProvisioningParametersInput) (*svcsdk.DescribeProvisioningParametersOutput, error) {
	return func(context.Context, *svcsdk.DescribeProvisioningParametersInput) (*svcsdk.DescribeProvisioningParametersOutput, error) {
		return &svcsdk.DescribeProvisioningParametersOutput{UsageInstructions: []svcsdktypes.UsageInstruction{
			{Type: aws.String("launchAsRole"), Value: aws.String("arn:aws:iam::123456789012:role/launch")},
			{Type: aws.String(usageTagUpdates), Value: aws.String(tagUpdates)},
		}}, nil
	}
}

func TestTagUpdatesNotAllowed(t *testing.T) {
	cases := map[string]struct {
		tagUpdates string
		upToDate   bool
		want       corev1.ConditionStatus
		wantTags   bool
	}{
		"NotAllowed": {tagUpdates: "NOT_ALLOWED", upToDate: true, want: corev1.ConditionFalse},
		"Allowed":    {tagUpdates: "ALLOWED", want: corev1.ConditionTrue, wantTags: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// Service Catalog still lists a tag that the spec removed.
			cr := provisionedProduct(withLastParams("Size", "small"), withTags("team", "a"))
			m := mock(detail(), recordWithTags("team", "a", "old", "x"), "Size", "small")
			m.sc.MockDescribeProvisioningParameters = usage(tc.tagUpdates)
			e := m.external()
			obs, err := e.Observe(context.Background(), cr)
			if err != nil {
				t.Fatalf("Observe(...): %v", err)
			}
			if obs.ResourceUpToDate != tc.upToDate {
				t.Errorf("Observe(...): up to date %t, want %t (%s)", obs.ResourceUpToDate, tc.upToDate, obs.Diff)
			}
			if got := cr.GetCondition(conditionTagsSynced).Status; got != tc.want {
				t.Errorf("TagsSynced = %s, want %s", got, tc.want)
			}

			// An update for another reason doesn't send the tags if AWS
			// would reject them.
			cr.Spec.ForProvider.ProvisioningParameters = params("Size", "large")
			if _, err := e.Update(context.Background(), cr); err != nil {
				t.Fatalf("Update(...): %v", err)
			}
			in := m.sc.Calls["UpdateProvisionedProduct"][0].(*svcsdk.UpdateProvisionedProductInput) //nolint:forcetypeassert // recorded by the mock
			if got := in.Tags != nil; got != tc.wantTags {
				t.Errorf("UpdateProvisionedProduct has tags: %t, want %t", got, tc.wantTags)
			}
		})
	}
}
