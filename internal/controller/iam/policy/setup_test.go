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

package policy

import (
	"context"
	"go/token"
	"net/url"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	svcsdk "github.com/aws/aws-sdk-go-v2/service/iam"
	svcsdktypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	svcapitypes "github.com/swisscom/crossplane-provider-aws-v2/apis/iam/v1alpha1"
	"github.com/swisscom/crossplane-provider-aws-v2/internal/clients/iam/fake"
)

const (
	testARN    = "arn:aws:iam::123456789012:policy/app/example"
	testPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::example/*"}]}`
	// testPolicyAWS is testPolicy as AWS may return it (before URL encoding).
	testPolicyAWS = `{"Statement": {"Resource": "arn:aws:s3:::example/*", "Action": "s3:GetObject", "Effect": "Allow"}, "Version": "2012-10-17"}`
)

var ignoreUnexported = cmp.FilterPath(func(p cmp.Path) bool {
	sf, ok := p.Index(-1).(cmp.StructField)
	return ok && !token.IsExported(sf.Name())
}, cmp.Ignore())

func policy(tags ...*svcapitypes.Tag) *svcapitypes.Policy {
	cr := &svcapitypes.Policy{ObjectMeta: metav1.ObjectMeta{Name: "policy", Namespace: "ns"}}
	meta.SetExternalName(cr, "example")
	cr.Spec.ForProvider.Path = aws.String("/app/")
	cr.Spec.ForProvider.PolicyDocument = aws.String(testPolicy)
	cr.Spec.ForProvider.Tags = tags
	return cr
}

func tag(k, v string) *svcapitypes.Tag {
	return &svcapitypes.Tag{Key: aws.String(k), Value: aws.String(v)}
}

func sdkTag(k, v string) svcsdktypes.Tag {
	return svcsdktypes.Tag{Key: aws.String(k), Value: aws.String(v)}
}

func awsPolicy(tags ...svcsdktypes.Tag) *svcsdktypes.Policy {
	return &svcsdktypes.Policy{
		Arn:              aws.String(testARN),
		PolicyName:       aws.String("example"),
		Path:             aws.String("/app/"),
		DefaultVersionId: aws.String("v2"),
		IsAttachable:     true,
		Tags:             tags,
	}
}

func newTestExternal(m *fake.MockClient) *external {
	h := &hooks{client: m, arnPrefix: func(context.Context) (string, error) { return "arn:aws:iam::123456789012:", nil }}
	return newExternal(nil, m, []option{h.setup})
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		cr       *svcapitypes.Policy
		policy   *svcsdktypes.Policy
		getErr   error
		document string
		wantARN  string
		want     managed.ExternalObservation
		wantErr  bool
	}{
		"NotFound": {
			cr:     policy(),
			getErr: &smithy.GenericAPIError{Code: "NoSuchEntity"},
		},
		"UpToDate": {
			cr:       policy(tag("team", "a")),
			policy:   awsPolicy(sdkTag("team", "a"), sdkTag("aws:cloudformation:stack-name", "s")),
			document: testPolicyAWS,
			want:     managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		"TagsUnmanaged": {
			cr:       policy(),
			policy:   awsPolicy(sdkTag("team", "a")),
			document: testPolicy,
			want:     managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		"DocumentAndTagsDiffer": {
			cr:       policy(tag("team", "b")),
			policy:   awsPolicy(sdkTag("team", "a")),
			document: `{"Version":"2012-10-17","Statement":[]}`,
			want: managed.ExternalObservation{
				ResourceExists: true,
				Diff:           "spec.forProvider fields differ from the observed state: policyDocument, tags",
			},
		},
		"DefaultPath": {
			cr: func() *svcapitypes.Policy {
				cr := policy()
				cr.Spec.ForProvider.Path = nil
				return cr
			}(),
			wantARN: "arn:aws:iam::123456789012:policy/example",
			getErr:  &smithy.GenericAPIError{Code: "NoSuchEntity"},
		},
		"PathChanged": {
			cr: func() *svcapitypes.Policy {
				cr := policy()
				cr.Status.AtProvider.ARN = aws.String("arn:aws:iam::123456789012:policy/old/example")
				return cr
			}(),
			wantErr: true,
		},
		"NameChanged": {
			cr: func() *svcapitypes.Policy {
				cr := policy()
				cr.Status.AtProvider.ARN = aws.String("arn:aws:iam::123456789012:policy/old/other")
				return cr
			}(),
			getErr: &smithy.GenericAPIError{Code: "NoSuchEntity"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := &fake.MockClient{
				MockGetPolicy: func(context.Context, *svcsdk.GetPolicyInput) (*svcsdk.GetPolicyOutput, error) {
					return &svcsdk.GetPolicyOutput{Policy: tc.policy}, tc.getErr
				},
				MockGetPolicyVersion: func(context.Context, *svcsdk.GetPolicyVersionInput) (*svcsdk.GetPolicyVersionOutput, error) {
					return &svcsdk.GetPolicyVersionOutput{PolicyVersion: &svcsdktypes.PolicyVersion{Document: aws.String(url.QueryEscape(tc.document))}}, nil
				},
			}
			obs, err := newTestExternal(m).Observe(context.Background(), tc.cr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Observe(...): err = %v, wantErr %v", err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.want, obs); diff != "" {
				t.Errorf("Observe(...): -want, +got:\n%s", diff)
			}
			if tc.wantErr {
				return
			}
			wantARN := testARN
			if tc.wantARN != "" {
				wantARN = tc.wantARN
			}
			if diff := cmp.Diff(&svcsdk.GetPolicyInput{PolicyArn: aws.String(wantARN)}, m.Calls["GetPolicy"][0], ignoreUnexported); diff != "" {
				t.Errorf("GetPolicy input: -want, +got:\n%s", diff)
			}
			if !obs.ResourceExists {
				return
			}
			want := &svcsdk.GetPolicyVersionInput{PolicyArn: aws.String(testARN), VersionId: aws.String("v2")}
			if diff := cmp.Diff(want, m.Calls["GetPolicyVersion"][0], ignoreUnexported); diff != "" {
				t.Errorf("GetPolicyVersion input: -want, +got:\n%s", diff)
			}
			if got := aws.ToString(tc.cr.Status.AtProvider.PolicyDocument); got != tc.document {
				t.Errorf("status.atProvider.policyDocument = %q, want %q", got, tc.document)
			}
			if got := tc.cr.GetCondition(xpv2.TypeReady).Reason; got != xpv2.ReasonAvailable {
				t.Errorf("Ready reason = %q, want %q", got, xpv2.ReasonAvailable)
			}
		})
	}
}

func versions(n int) []svcsdktypes.PolicyVersion {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	vs := make([]svcsdktypes.PolicyVersion, 0, n)
	// Newest first, as IAM lists them; the newest is the default.
	for i := n; i >= 1; i-- {
		vs = append(vs, svcsdktypes.PolicyVersion{
			VersionId:        aws.String("v" + string(rune('0'+i))),
			IsDefaultVersion: i == n,
			CreateDate:       aws.Time(now.Add(time.Duration(i) * time.Hour)),
		})
	}
	return vs
}

func TestUpdate(t *testing.T) {
	cases := map[string]struct {
		versions    []svcsdktypes.PolicyVersion
		wantDeleted []any
		wantTag     []any
	}{
		"FewVersions": {
			versions: versions(2),
			wantTag:  []any{&svcsdk.TagPolicyInput{PolicyArn: aws.String(testARN), Tags: []svcsdktypes.Tag{sdkTag("team", "b")}}},
		},
		"MaxVersions": {
			versions:    versions(maxVersions),
			wantDeleted: []any{&svcsdk.DeletePolicyVersionInput{PolicyArn: aws.String(testARN), VersionId: aws.String("v1")}},
			wantTag:     []any{&svcsdk.TagPolicyInput{PolicyArn: aws.String(testARN), Tags: []svcsdktypes.Tag{sdkTag("team", "b")}}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := &fake.MockClient{
				MockGetPolicy: func(context.Context, *svcsdk.GetPolicyInput) (*svcsdk.GetPolicyOutput, error) {
					return &svcsdk.GetPolicyOutput{Policy: awsPolicy(sdkTag("old", "x"))}, nil
				},
				MockGetPolicyVersion: func(context.Context, *svcsdk.GetPolicyVersionInput) (*svcsdk.GetPolicyVersionOutput, error) {
					return &svcsdk.GetPolicyVersionOutput{PolicyVersion: &svcsdktypes.PolicyVersion{Document: aws.String("%7B%7D")}}, nil
				},
				MockListPolicyVersions: func(context.Context, *svcsdk.ListPolicyVersionsInput) (*svcsdk.ListPolicyVersionsOutput, error) {
					return &svcsdk.ListPolicyVersionsOutput{Versions: tc.versions}, nil
				},
			}
			e := newTestExternal(m)
			cr := policy(tag("team", "b"))
			if _, err := e.Observe(context.Background(), cr); err != nil {
				t.Fatalf("Observe(...): %v", err)
			}
			if _, err := e.Update(context.Background(), cr); err != nil {
				t.Fatalf("Update(...): %v", err)
			}
			if diff := cmp.Diff(tc.wantDeleted, m.Calls["DeletePolicyVersion"], ignoreUnexported); diff != "" {
				t.Errorf("DeletePolicyVersion inputs: -want, +got:\n%s", diff)
			}
			wantCreate := []any{&svcsdk.CreatePolicyVersionInput{PolicyArn: aws.String(testARN), PolicyDocument: aws.String(testPolicy), SetAsDefault: true}}
			if diff := cmp.Diff(wantCreate, m.Calls["CreatePolicyVersion"], ignoreUnexported); diff != "" {
				t.Errorf("CreatePolicyVersion inputs: -want, +got:\n%s", diff)
			}
			wantUntag := []any{&svcsdk.UntagPolicyInput{PolicyArn: aws.String(testARN), TagKeys: []string{"old"}}}
			if diff := cmp.Diff(wantUntag, m.Calls["UntagPolicy"], ignoreUnexported); diff != "" {
				t.Errorf("UntagPolicy inputs: -want, +got:\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantTag, m.Calls["TagPolicy"], ignoreUnexported); diff != "" {
				t.Errorf("TagPolicy inputs: -want, +got:\n%s", diff)
			}
		})
	}
}

func TestCreate(t *testing.T) {
	m := &fake.MockClient{MockCreatePolicy: func(context.Context, *svcsdk.CreatePolicyInput) (*svcsdk.CreatePolicyOutput, error) {
		return &svcsdk.CreatePolicyOutput{Policy: awsPolicy()}, nil
	}}
	cr := policy(tag("team", "a"))
	if _, err := newTestExternal(m).Create(context.Background(), cr); err != nil {
		t.Fatalf("Create(...): %v", err)
	}
	want := &svcsdk.CreatePolicyInput{
		PolicyName:     aws.String("example"),
		Path:           aws.String("/app/"),
		PolicyDocument: aws.String(testPolicy),
		Tags:           []svcsdktypes.Tag{sdkTag("team", "a")},
	}
	if diff := cmp.Diff(want, m.Calls["CreatePolicy"][0], ignoreUnexported); diff != "" {
		t.Errorf("CreatePolicy input: -want, +got:\n%s", diff)
	}
}

func TestDelete(t *testing.T) {
	notFound := &smithy.GenericAPIError{Code: "NoSuchEntity"}
	cases := map[string]struct {
		listErr     error
		deleteErr   error
		wantDeleted []any
		wantDelete  bool
		wantErr     bool
	}{
		"DeletesOtherVersions": {
			wantDeleted: []any{
				&svcsdk.DeletePolicyVersionInput{PolicyArn: aws.String(testARN), VersionId: aws.String("v2")},
				&svcsdk.DeletePolicyVersionInput{PolicyArn: aws.String(testARN), VersionId: aws.String("v1")},
			},
			wantDelete: true,
		},
		"AlreadyGone": {listErr: notFound},
		"DeleteFailed": {
			deleteErr: &smithy.GenericAPIError{Code: "DeleteConflict"},
			wantDeleted: []any{
				&svcsdk.DeletePolicyVersionInput{PolicyArn: aws.String(testARN), VersionId: aws.String("v2")},
				&svcsdk.DeletePolicyVersionInput{PolicyArn: aws.String(testARN), VersionId: aws.String("v1")},
			},
			wantDelete: true,
			wantErr:    true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := &fake.MockClient{
				MockListPolicyVersions: func(context.Context, *svcsdk.ListPolicyVersionsInput) (*svcsdk.ListPolicyVersionsOutput, error) {
					return &svcsdk.ListPolicyVersionsOutput{Versions: versions(3)}, tc.listErr
				},
				MockDeletePolicy: func(context.Context, *svcsdk.DeletePolicyInput) (*svcsdk.DeletePolicyOutput, error) {
					return &svcsdk.DeletePolicyOutput{}, tc.deleteErr
				},
			}
			_, err := newTestExternal(m).Delete(context.Background(), policy())
			if (err != nil) != tc.wantErr {
				t.Fatalf("Delete(...): err = %v, wantErr %v", err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.wantDeleted, m.Calls["DeletePolicyVersion"], ignoreUnexported); diff != "" {
				t.Errorf("DeletePolicyVersion inputs: -want, +got:\n%s", diff)
			}
			if got := len(m.Calls["DeletePolicy"]) > 0; got != tc.wantDelete {
				t.Errorf("DeletePolicy called = %v, want %v", got, tc.wantDelete)
			}
			if tc.wantDelete {
				if diff := cmp.Diff(&svcsdk.DeletePolicyInput{PolicyArn: aws.String(testARN)}, m.Calls["DeletePolicy"][0], ignoreUnexported); diff != "" {
					t.Errorf("DeletePolicy input: -want, +got:\n%s", diff)
				}
			}
		})
	}
}

func TestDeleteAfterPathChange(t *testing.T) {
	cr := policy()
	cr.Spec.ForProvider.Path = aws.String("/new/")
	cr.Status.AtProvider.ARN = aws.String(testARN)
	now := metav1.Now()
	cr.SetDeletionTimestamp(&now)
	m := &fake.MockClient{}
	if _, err := newTestExternal(m).Delete(context.Background(), cr); err != nil {
		t.Fatalf("Delete(...): %v", err)
	}
	if diff := cmp.Diff(&svcsdk.DeletePolicyInput{PolicyArn: aws.String(testARN)}, m.Calls["DeletePolicy"][0], ignoreUnexported); diff != "" {
		t.Errorf("DeletePolicy input: -want, +got:\n%s", diff)
	}
}

type fakeIdentity struct{ calls int }

func (f *fakeIdentity) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	f.calls++
	return &sts.GetCallerIdentityOutput{Arn: aws.String("arn:aws-cn:sts::123456789012:assumed-role/provider/session")}, nil
}

func TestARNPrefixes(t *testing.T) {
	c := &arnPrefixes{}
	id := &fakeIdentity{}
	for _, key := range []string{"AKIA1", "AKIA1", "AKIA2"} {
		creds := credentials.NewStaticCredentialsProvider(key, "secret", "")
		got, err := c.get(context.Background(), creds, id)
		if err != nil {
			t.Fatalf("get(...): %v", err)
		}
		if want := "arn:aws-cn:iam::123456789012:"; got != want {
			t.Errorf("get(...) = %q, want %q", got, want)
		}
	}
	if id.calls != 2 {
		t.Errorf("GetCallerIdentity calls = %d, want 2 (one per access key)", id.calls)
	}
}

func TestWithoutDocument(t *testing.T) {
	m := &fake.MockClient{
		MockGetPolicy: func(context.Context, *svcsdk.GetPolicyInput) (*svcsdk.GetPolicyOutput, error) {
			return &svcsdk.GetPolicyOutput{Policy: awsPolicy()}, nil
		},
		MockGetPolicyVersion: func(context.Context, *svcsdk.GetPolicyVersionInput) (*svcsdk.GetPolicyVersionOutput, error) {
			return &svcsdk.GetPolicyVersionOutput{PolicyVersion: &svcsdktypes.PolicyVersion{Document: aws.String(url.QueryEscape(testPolicy))}}, nil
		},
	}
	e := newTestExternal(m)
	cr := policy()
	cr.Spec.ForProvider.PolicyDocument = nil
	obs, err := e.Observe(context.Background(), cr)
	if err != nil {
		t.Fatalf("Observe(...): %v", err)
	}
	if !obs.ResourceUpToDate {
		t.Errorf("Observe(...): not up to date: %s", obs.Diff)
	}
	if got := aws.ToString(cr.Status.AtProvider.PolicyDocument); got != testPolicy {
		t.Errorf("status.atProvider.policyDocument = %q, want %q", got, testPolicy)
	}
	if _, err := e.Create(context.Background(), cr); err == nil {
		t.Error("Create(...): want error without policyDocument")
	}
	if n := len(m.Calls["CreatePolicy"]); n != 0 {
		t.Errorf("CreatePolicy called %d times, want 0", n)
	}
}
