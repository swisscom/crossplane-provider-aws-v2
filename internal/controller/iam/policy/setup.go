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
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	svcsdk "github.com/aws/aws-sdk-go-v2/service/iam"
	svcsdktypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	svcapitypes "github.com/swisscom/crossplane-provider-aws-v2/apis/iam/v1alpha1"
	awsclient "github.com/swisscom/crossplane-provider-aws-v2/internal/clients/aws"
	"github.com/swisscom/crossplane-provider-aws-v2/internal/utils/compare"
	pointer "github.com/swisscom/crossplane-provider-aws-v2/internal/utils/pointer"
)

const (
	// maxVersions is the most versions IAM keeps of a managed policy.
	maxVersions = 5
	// defaultPath is the path IAM uses if none is given.
	defaultPath = "/"
	// maxCachedPrefixes bounds the ARN prefix cache; temporary credentials
	// get a new access key ID on every refresh.
	maxCachedPrefixes = 100

	errNotObserved    = "the policy was not observed before the update"
	errFmtImmutable   = "%s cannot be changed after creation: it is %q in AWS but %q in the spec; create a new Policy instead"
	errFmtPathChanged = "path cannot be changed after creation: it is %q in AWS but %q in the spec; IAM can't move a policy, and its name stays taken until the policy is deleted"
	errNoDocument     = "spec.forProvider.policyDocument is required to create a policy"
	errCredentials    = "cannot retrieve AWS credentials"
	errCallerIdentity = "cannot get the AWS account of the credentials"
	errParseARN       = "cannot parse the ARN of the credentials"
	errGetVersion     = "cannot get the default policy version"
	errDecodeDocument = "cannot decode the policy document"
	errListVersions   = "cannot list policy versions"
	errCreateVersion  = "cannot create a policy version"
	errDeleteVersion  = "cannot delete a policy version"
	errTagPolicy      = "cannot add tags"
	errUntagPolicy    = "cannot remove tags"
)

// Fields of PolicyParameters (JSON names) that isUpToDate compares.
const (
	fieldPolicyDocument = "policyDocument"
	fieldTags           = "tags"
)

// hooks keeps what Observe found for Update: the reconciler calls Update in
// the same reconcile, on the same external client.
type hooks struct {
	client Client
	// arnPrefix returns "arn:<partition>:iam::<account>:" for the
	// credentials of the client.
	arnPrefix func(context.Context) (string, error)

	// arn is the ARN of the observed policy, diff its differing fields.
	arn  string
	diff []string
	// tagsAdd and tagsRemove make the policy's tags equal the desired ones.
	tagsAdd    []svcsdktypes.Tag
	tagsRemove []string
}

// policyARN builds the ARN of the policy from its name (the external name)
// and path. A path that differs from the one of the observed policy is an
// error: IAM can't move a policy, and the name is still taken by the policy
// at the old path.
func (h *hooks) policyARN(ctx context.Context, cr *svcapitypes.Policy) (string, error) {
	name := meta.GetExternalName(cr)
	path := defaultPath
	if p := cr.Spec.ForProvider.Path; p != nil && *p != "" {
		path = *p
	}
	observed := pointer.StringValue(cr.Status.AtProvider.ARN)
	if oldPath, oldName, ok := splitPolicyARN(observed); ok && oldName == name && oldPath != path {
		// A deleted resource deletes the policy it manages.
		if meta.WasDeleted(cr) {
			return observed, nil
		}
		return "", errors.Errorf(errFmtPathChanged, oldPath, path)
	}
	prefix, err := h.arnPrefix(ctx)
	if err != nil {
		return "", err
	}
	return prefix + "policy" + path + name, nil
}

// splitPolicyARN returns the path and name of a policy ARN.
func splitPolicyARN(s string) (path, name string, ok bool) {
	a, err := arn.Parse(s)
	if err != nil {
		return "", "", false
	}
	res, ok := strings.CutPrefix(a.Resource, "policy/")
	if !ok {
		return "", "", false
	}
	i := strings.LastIndex(res, "/")
	return "/" + res[:i+1], res[i+1:], true
}

func (h *hooks) preObserve(ctx context.Context, cr *svcapitypes.Policy, obj *svcsdk.GetPolicyInput) error {
	a, err := h.policyARN(ctx, cr)
	obj.PolicyArn = aws.String(a)
	return err
}

func postObserve(_ context.Context, cr *svcapitypes.Policy, _ *svcsdk.GetPolicyOutput, obs managed.ExternalObservation, err error) (managed.ExternalObservation, error) {
	if err != nil || !obs.ResourceExists {
		return obs, err
	}
	cr.SetConditions(xpv2.Available())
	return obs, nil
}

func preCreate(_ context.Context, cr *svcapitypes.Policy, obj *svcsdk.CreatePolicyInput) error {
	if cr.Spec.ForProvider.PolicyDocument == nil {
		return errors.New(errNoDocument)
	}
	obj.PolicyName = aws.String(meta.GetExternalName(cr))
	return nil
}

// checkImmutable returns an error if the description, which IAM can't
// change, differs from the policy. Name and path are part of the ARN.
func checkImmutable(p *svcapitypes.PolicyParameters, pol *svcsdktypes.Policy) error {
	if p.Description != nil && *p.Description != pointer.StringValue(pol.Description) {
		return errors.Errorf(errFmtImmutable, "description", pointer.StringValue(pol.Description), *p.Description)
	}
	return nil
}

// isUpToDate reads the document of the default policy version into the
// status and compares it and the tags, if the spec sets them.
func (h *hooks) isUpToDate(ctx context.Context, cr *svcapitypes.Policy, resp *svcsdk.GetPolicyOutput) (bool, string, error) {
	pol := resp.Policy
	p := &cr.Spec.ForProvider
	if err := checkImmutable(p, pol); err != nil {
		return false, "", err
	}
	h.arn = aws.ToString(pol.Arn)
	h.diff = nil

	v, err := h.client.GetPolicyVersion(ctx, &svcsdk.GetPolicyVersionInput{PolicyArn: pol.Arn, VersionId: pol.DefaultVersionId})
	if err != nil {
		return false, "", awsclient.Wrap(err, errGetVersion)
	}
	doc, err := decodeDocument(v.PolicyVersion)
	if err != nil {
		return false, "", err
	}
	cr.Status.AtProvider.PolicyDocument = doc
	if !compare.PolicyEqual(p.PolicyDocument, doc) {
		h.diff = append(h.diff, fieldPolicyDocument)
	}
	if p.Tags != nil {
		h.tagsAdd, h.tagsRemove = diffTags(p.Tags, pol.Tags)
		if len(h.tagsAdd)+len(h.tagsRemove) > 0 {
			h.diff = append(h.diff, fieldTags)
		}
	}
	return len(h.diff) == 0, compare.Message(h.diff), nil
}

// decodeDocument returns the document of a policy version: IAM returns it
// URL-encoded.
func decodeDocument(v *svcsdktypes.PolicyVersion) (*string, error) {
	if v == nil || v.Document == nil {
		return nil, nil
	}
	doc, err := url.QueryUnescape(*v.Document)
	if err != nil {
		return nil, errors.Wrap(err, errDecodeDocument)
	}
	return &doc, nil
}

// diffTags returns the tags to add (new or changed values) and the keys to
// remove so that the policy's tags equal the desired ones. Tags reserved by
// AWS are left alone.
func diffTags(desired []*svcapitypes.Tag, current []svcsdktypes.Tag) (add []svcsdktypes.Tag, remove []string) {
	want := desiredTags(desired)
	have := make(map[string]string, len(current))
	for _, t := range current {
		have[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	for k, v := range want {
		if cv, ok := have[k]; !ok || cv != v {
			add = append(add, svcsdktypes.Tag{Key: aws.String(k), Value: aws.String(v)})
		}
	}
	sort.Slice(add, func(i, j int) bool { return *add[i].Key < *add[j].Key })
	for k := range have {
		if _, ok := want[k]; !ok && !awsclient.IsAWSTag(k) {
			remove = append(remove, k)
		}
	}
	sort.Strings(remove)
	return add, remove
}

func desiredTags(desired []*svcapitypes.Tag) map[string]string {
	want := make(map[string]string, len(desired))
	for _, t := range desired {
		if t != nil && t.Key != nil {
			want[*t.Key] = pointer.StringValue(t.Value)
		}
	}
	return want
}

// update changes what isUpToDate found to differ. IAM has no operation to
// change a policy document: a new version is created and set as default.
func (h *hooks) update(ctx context.Context, cr *svcapitypes.Policy) (managed.ExternalUpdate, error) {
	if h.arn == "" {
		return managed.ExternalUpdate{}, errors.New(errNotObserved)
	}
	arn := aws.String(h.arn)
	if slices.Contains(h.diff, fieldPolicyDocument) {
		if err := h.createVersion(ctx, arn, cr.Spec.ForProvider.PolicyDocument); err != nil {
			return managed.ExternalUpdate{}, err
		}
	}
	if slices.Contains(h.diff, fieldTags) {
		if len(h.tagsRemove) > 0 {
			if _, err := h.client.UntagPolicy(ctx, &svcsdk.UntagPolicyInput{PolicyArn: arn, TagKeys: h.tagsRemove}); err != nil {
				return managed.ExternalUpdate{}, awsclient.Wrap(err, errUntagPolicy)
			}
		}
		if len(h.tagsAdd) > 0 {
			if _, err := h.client.TagPolicy(ctx, &svcsdk.TagPolicyInput{PolicyArn: arn, Tags: h.tagsAdd}); err != nil {
				return managed.ExternalUpdate{}, awsclient.Wrap(err, errTagPolicy)
			}
		}
	}
	return managed.ExternalUpdate{}, nil
}

// createVersion creates a new default version with the document. If the
// policy has the most versions IAM allows, the oldest non-default one is
// deleted first.
func (h *hooks) createVersion(ctx context.Context, arn, document *string) error {
	versions, err := h.listVersions(ctx, arn)
	if err != nil {
		return err
	}
	if len(versions) >= maxVersions {
		var oldest *svcsdktypes.PolicyVersion
		for i := range versions {
			v := &versions[i]
			if !v.IsDefaultVersion && (oldest == nil || aws.ToTime(v.CreateDate).Before(aws.ToTime(oldest.CreateDate))) {
				oldest = v
			}
		}
		if oldest != nil {
			if _, err := h.client.DeletePolicyVersion(ctx, &svcsdk.DeletePolicyVersionInput{PolicyArn: arn, VersionId: oldest.VersionId}); err != nil {
				return awsclient.Wrap(err, errDeleteVersion)
			}
		}
	}
	_, err = h.client.CreatePolicyVersion(ctx, &svcsdk.CreatePolicyVersionInput{PolicyArn: arn, PolicyDocument: document, SetAsDefault: true})
	return awsclient.Wrap(err, errCreateVersion)
}

// listVersions returns all versions of the policy; there are at most
// maxVersions, so one page has all of them.
func (h *hooks) listVersions(ctx context.Context, arn *string) ([]svcsdktypes.PolicyVersion, error) {
	out, err := h.client.ListPolicyVersions(ctx, &svcsdk.ListPolicyVersionsInput{PolicyArn: arn})
	if err != nil {
		return nil, awsclient.Wrap(err, errListVersions)
	}
	return out.Versions, nil
}

// preDelete deletes the non-default versions: IAM deletes only policies
// that have just the default version.
func (h *hooks) preDelete(ctx context.Context, cr *svcapitypes.Policy, obj *svcsdk.DeletePolicyInput) (bool, error) {
	a, err := h.policyARN(ctx, cr)
	if err != nil {
		return false, err
	}
	obj.PolicyArn = aws.String(a)
	versions, err := h.listVersions(ctx, obj.PolicyArn)
	if IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	for _, v := range versions {
		if v.IsDefaultVersion {
			continue
		}
		_, err := h.client.DeletePolicyVersion(ctx, &svcsdk.DeletePolicyVersionInput{PolicyArn: obj.PolicyArn, VersionId: v.VersionId})
		if err != nil && !IsNotFound(err) {
			return false, awsclient.Wrap(err, errDeleteVersion)
		}
	}
	return false, nil
}

func (h *hooks) setup(e *external) {
	e.preObserve = h.preObserve
	e.postObserve = postObserve
	e.isUpToDate = h.isUpToDate
	e.update = h.update
	e.preCreate = preCreate
	e.preDelete = h.preDelete
}

type callerIdentityClient interface {
	GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// arnPrefixes caches the ARN prefix of the account by access key ID, so
// that STS is called once per credentials, not on every reconcile.
type arnPrefixes struct {
	mu       sync.Mutex
	prefixes map[string]string
}

func (c *arnPrefixes) get(ctx context.Context, creds aws.CredentialsProvider, id callerIdentityClient) (string, error) {
	var key string
	if creds != nil {
		v, err := creds.Retrieve(ctx)
		if err != nil {
			return "", errors.Wrap(err, errCredentials)
		}
		key = v.AccessKeyID
	}
	c.mu.Lock()
	prefix, ok := c.prefixes[key]
	c.mu.Unlock()
	if ok {
		return prefix, nil
	}
	out, err := id.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", awsclient.Wrap(err, errCallerIdentity)
	}
	a, err := arn.Parse(aws.ToString(out.Arn))
	if err != nil {
		return "", errors.Wrap(err, errParseARN)
	}
	prefix = "arn:" + a.Partition + ":iam::" + a.AccountID + ":"
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prefixes == nil || len(c.prefixes) >= maxCachedPrefixes {
		c.prefixes = map[string]string{}
	}
	c.prefixes[key] = prefix
	return prefix, nil
}

// customConnector replaces the generated connector: building the policy ARN
// needs an STS client besides the IAM one.
type customConnector struct {
	kube     client.Client
	usage    awsclient.Tracker
	prefixes *arnPrefixes
}

func (c *customConnector) Connect(ctx context.Context, cr *svcapitypes.Policy) (managed.TypedExternalClient[*svcapitypes.Policy], error) {
	cfg, err := awsclient.GetConfig(ctx, c.kube, c.usage, cr, awsclient.GlobalRegion)
	if err != nil {
		return nil, errors.Wrap(err, errCreateConfig)
	}
	// Both clients are built from the same config, so that they share
	// credentials, endpoint and API options.
	stsClient := sts.NewFromConfig(cfg)
	h := &hooks{
		client: svcsdk.NewFromConfig(cfg),
		arnPrefix: func(ctx context.Context) (string, error) {
			return c.prefixes.get(ctx, cfg.Credentials, stsClient)
		},
	}
	return newExternal(c.kube, h.client, []option{h.setup}), nil
}

func init() {
	configure = func(mgr ctrl.Manager, _ controller.Options) ([]option, []managed.ReconcilerOption, error) {
		c := &customConnector{kube: mgr.GetClient(), usage: awsclient.NewUsageTracker(mgr.GetClient()), prefixes: &arnPrefixes{}}
		return nil, []managed.ReconcilerOption{managed.WithTypedExternalConnector[*svcapitypes.Policy](c)}, nil
	}
}
