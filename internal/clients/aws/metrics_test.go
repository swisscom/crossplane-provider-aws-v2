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

package aws

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/smithy-go/middleware"
	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	cwlv1alpha1 "github.com/swisscom/crossplane-provider-aws-v2/apis/cloudwatchlogs/v1alpha1"
	"github.com/swisscom/crossplane-provider-aws-v2/apis/v1alpha1"
)

// responses is an HTTP client that returns the given responses in order:
// an AWS error code, or "" for success.
type responses []string

func (r *responses) Do(*http.Request) (*http.Response, error) {
	code := (*r)[0]
	*r = (*r)[1:]
	if code == "" {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	}
	return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"X-Amzn-Errortype": {code}}, Body: io.NopCloser(strings.NewReader(`{"__type":"` + code + `","message":"x"}`))}, nil
}

func logGroup(namespace, name string) *cwlv1alpha1.LogGroup {
	return &cwlv1alpha1.LogGroup{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}

func resetMetrics() {
	apiCalls.Reset()
	mrAPICalls.Reset()
	mrReconciles.Reset()
}

// describeLogGroups sends one DescribeLogGroups through an SDK client with
// the given middlewares, retrying without delay.
func describeLogGroups(t *testing.T, codes []string, opts ...func(*middleware.Stack) error) {
	t.Helper()
	r := responses(codes)
	c := cloudwatchlogs.NewFromConfig(aws.Config{
		Region:      "eu-central-1",
		Credentials: credentials.NewStaticCredentialsProvider("id", "secret", ""),
		HTTPClient:  &r,
		APIOptions:  opts,
		Retryer: func() aws.Retryer {
			return retry.NewStandard(func(o *retry.StandardOptions) {
				o.MaxAttempts = len(codes)
				o.RateLimiter = ratelimit.None
				o.Backoff = retry.BackoffDelayerFunc(func(int, error) (time.Duration, error) { return 0, nil })
			})
		},
	})
	_, _ = c.DescribeLogGroups(context.Background(), &cloudwatchlogs.DescribeLogGroupsInput{})
}

func TestRecordRequests(t *testing.T) {
	resetMetrics()
	// A throttled attempt, then a successful retry, then a request that
	// fails with an error that isn't retried.
	describeLogGroups(t, []string{"ThrottlingException", ""}, recordRequests)
	describeLogGroups(t, []string{"ResourceNotFoundException"}, recordRequests)

	for result, want := range map[string]float64{"ThrottlingException": 1, resultSuccess: 1, "ResourceNotFoundException": 1} {
		if got := testutil.ToFloat64(apiCalls.WithLabelValues("cloudwatchlogs", "DescribeLogGroups", result)); got != want {
			t.Errorf("api_calls_total{result=%q} = %v, want %v", result, got, want)
		}
	}
}

func TestManagedResourceMetrics(t *testing.T) {
	s := runtime.NewScheme()
	if err := cwlv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	kube := fake.NewClientBuilder().WithScheme(s).Build()

	cases := map[string]struct {
		kinds []string
		want  bool
	}{
		"Off":      {},
		"Kind":     {kinds: []string{"LogGroup.cloudwatchlogs"}, want: true},
		"All":      {kinds: []string{MetricsAllKinds}, want: true},
		"Other":    {kinds: []string{"DBInstance.rds"}},
		"SameKind": {kinds: []string{"LogGroup.rds"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resetMetrics()
			if err := EnableManagedResourceMetrics(tc.kinds); err != nil {
				t.Fatal(err)
			}
			count := managedResourceMetrics.connected(kube, logGroup("team-a", "logs"))
			if got := count != nil; got != tc.want {
				t.Fatalf("connected(...) returned a middleware: %t, want %t", got, tc.want)
			}
			if !tc.want {
				return
			}
			describeLogGroups(t, []string{"ThrottlingException", ""}, count)
			const group = "cloudwatchlogs.aws2.crossplane.io"
			if got := testutil.ToFloat64(mrAPICalls.WithLabelValues(group, "LogGroup", "team-a", "logs", "cloudwatchlogs", "DescribeLogGroups")); got != 2 {
				t.Errorf("managed_resource_api_calls_total = %v, want 2 (an attempt and its retry)", got)
			}
			if got := testutil.ToFloat64(mrReconciles.WithLabelValues(group, "LogGroup", "team-a", "logs")); got != 1 {
				t.Errorf("managed_resource_reconciles_total = %v, want 1", got)
			}
		})
	}
	if err := EnableManagedResourceMetrics([]string{"LogGroup"}); err == nil {
		t.Error("EnableManagedResourceMetrics([LogGroup]): no error, want one for the missing service")
	}
	if err := EnableManagedResourceMetrics(nil); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveStaleManagedResourceMetrics(t *testing.T) {
	s := runtime.NewScheme()
	if err := cwlv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	kube := fake.NewClientBuilder().WithScheme(s).Build()
	resetMetrics()
	now := time.Unix(0, 0)
	r := newResourceMetrics(map[string]bool{MetricsAllKinds: true}, func() time.Time { return now })

	r.connected(kube, logGroup("team-a", "deleted"))
	now = now.Add(20 * time.Minute)
	r.connected(kube, logGroup("team-a", "alive"))
	now = now.Add(20 * time.Minute)
	r.removeStale(30 * time.Minute)

	if got := testutil.CollectAndCount(mrReconciles); got != 1 {
		t.Errorf("series after removing stale ones: %d, want 1", got)
	}
	if got := testutil.ToFloat64(mrReconciles.WithLabelValues("cloudwatchlogs.aws2.crossplane.io", "LogGroup", "team-a", "alive")); got != 1 {
		t.Errorf("series of the resource that is still reconciled = %v, want 1", got)
	}
}

// TestNewConfigCountsRequests checks that a config from NewConfig counts the
// STS requests of its credentials providers (web identity, then assume role),
// and every other request once, and that configs built for later reconciles
// reuse the credentials unless the assume role options differ.
func TestNewConfigCountsRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Target") != "" { // CloudWatch Logs (JSON protocol)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		_ = r.ParseForm()
		a := r.Form.Get("Action") // STS (query protocol)
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, `<`+a+`Response><`+a+`Result><Credentials><AccessKeyId>id</AccessKeyId><SecretAccessKey>secret</SecretAccessKey><SessionToken>token</SessionToken><Expiration>2100-01-01T00:00:00Z</Expiration></Credentials></`+a+`Result></`+a+`Response>`)
	}))
	defer srv.Close()
	// Before the config is loaded, so that the STS clients use the test
	// server too; the default config is loaded again with it.
	t.Setenv("AWS_ENDPOINT_URL", srv.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_PROFILE", "")
	resetDefaultConfig(t)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("jwt"), 0o600); err != nil {
		t.Fatal(err)
	}
	resetMetrics()

	spec := &v1alpha1.ProviderConfigSpec{
		Credentials:               v1alpha1.ProviderCredentials{Source: v1alpha1.CredentialsSourceWebIdentity},
		AssumeRoleWithWebIdentity: &v1alpha1.AssumeRoleWithWebIdentityOptions{RoleARN: "arn:aws:iam::123456789012:role/web", TokenFile: &token},
		AssumeRole:                &v1alpha1.AssumeRoleOptions{RoleARN: "arn:aws:iam::123456789012:role/r"},
	}
	other := *spec
	other.AssumeRole = &v1alpha1.AssumeRoleOptions{RoleARN: spec.AssumeRole.RoleARN, ExternalID: aws.String("tenant-b")}
	for _, s := range []*v1alpha1.ProviderConfigSpec{spec, spec, &other} {
		cfg, err := NewConfig(context.Background(), nil, s, "", "eu-central-1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cloudwatchlogs.NewFromConfig(cfg).DescribeLogGroups(context.Background(), &cloudwatchlogs.DescribeLogGroupsInput{}); err != nil {
			t.Fatal(err)
		}
	}
	for k, want := range map[[2]string]float64{
		{"sts", "AssumeRoleWithWebIdentity"}:    1,
		{"sts", "AssumeRole"}:                   2,
		{"cloudwatchlogs", "DescribeLogGroups"}: 3,
	} {
		if got := testutil.ToFloat64(apiCalls.WithLabelValues(k[0], k[1], resultSuccess)); got != want {
			t.Errorf("api_calls_total{service=%q, operation=%q} = %v, want %v", k[0], k[1], got, want)
		}
	}
}

// resetDefaultConfig makes the next defaultConfig load the config again and
// drops the shared credentials, also after the test.
func resetDefaultConfig(t *testing.T) {
	t.Helper()
	reset := func() {
		defaultMu.Lock()
		defaultCfg = nil
		defaultMu.Unlock()
		credentialCachesMu.Lock()
		clear(credentialCaches)
		credentialCachesMu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}
