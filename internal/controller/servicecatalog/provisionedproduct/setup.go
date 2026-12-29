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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cfsdk "github.com/aws/aws-sdk-go-v2/service/cloudformation"
	svcsdk "github.com/aws/aws-sdk-go-v2/service/servicecatalog"
	svcsdktypes "github.com/aws/aws-sdk-go-v2/service/servicecatalog/types"
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	svcapitypes "github.com/swisscom/crossplane-provider-aws-v2/apis/servicecatalog/v1alpha1"
	awsclient "github.com/swisscom/crossplane-provider-aws-v2/internal/clients/aws"
	"github.com/swisscom/crossplane-provider-aws-v2/internal/utils/compare"
	"github.com/swisscom/crossplane-provider-aws-v2/internal/utils/tags"
)

const (
	// outputStackARN is the output with the stack ARN that Service Catalog
	// adds to provisioned products of CloudFormation products.
	outputStackARN = "CloudformationStackARN"
	// tagSetKey is a tag the controller adds with a hash of the managed tags.
	// Service Catalog replaces its tags of a provisioned product only if an
	// update adds or changes a tag; an update that only removes tags leaves
	// them in Service Catalog but removes them from the CloudFormation stack.
	// The hash changes with every change of the managed tags, so a removal
	// is applied to both.
	tagSetKey = "aws2.crossplane.io/tag-set"
	// usageTagUpdates is the usage instruction of DescribeProvisioningParameters
	// that says whether a product allows tag updates.
	usageTagUpdates = "tagUpdateOnProvisionedProduct"
	// noEchoValue is what CloudFormation returns for NoEcho parameters.
	noEchoValue = "****"

	recordTypeProvision = "PROVISION_PRODUCT"
	recordTypeTerminate = "TERMINATE_PROVISIONED_PRODUCT"

	msgUnderChange    = "the provisioned product is being updated"
	msgPlanInProgress = "the provisioned product is awaiting plan approval"

	msgTagUpdatesNotAllowed = "the tags differ from the spec, but the product doesn't allow tag updates (RESOURCE_UPDATE constraint with TagUpdatesOnProvisionedProduct: ALLOWED), so they aren't updated"

	errRegisterMetrics = "cannot register the cache metrics"

	errDescribeRecord     = "cannot describe the provisioning record"
	errDescribeProduct    = "cannot describe the product"
	errGetOutputs         = "cannot get the outputs of the provisioned product"
	errDescribeParameters = "cannot describe the provisioning parameters of the new version"
	errListLaunchPaths    = "cannot list the launch paths of the product"
	errLaunchPath         = "cannot choose a launch path to describe the parameters of the new version: the product doesn't have exactly one, set pathID or pathName"
	errDescribeStack      = "cannot describe the CloudFormation stack of the provisioned product"
	errStackNotFound      = "the CloudFormation stack of the provisioned product does not exist"
	errProductNotFound    = "product %q not found"
	errArtifactNotFound   = "provisioning artifact %q not found in the product"
	errProductExclusive   = "productID and productName are mutually exclusive"
	errArtifactExclusive  = "provisioningArtifactID and provisioningArtifactName are mutually exclusive"
)

// The TagsSynced condition tells whether the tags in AWS are those of the
// spec. It is False if they differ but the product doesn't allow tag
// updates; Synced isn't affected.
const (
	conditionTagsSynced        xpv2.ConditionType   = "TagsSynced"
	reasonTagsSynced           xpv2.ConditionReason = "Synced"
	reasonTagUpdatesNotAllowed xpv2.ConditionReason = "TagUpdatesNotAllowed"
)

// Fields of ProvisionedProductParameters (JSON names) that isUpToDate
// compares in addition to DiffUpdatableParameters.
const (
	fieldProductName  = "productName"
	fieldArtifactName = "provisioningArtifactName"
	fieldProductID    = "productID"
	fieldArtifactID   = "provisioningArtifactID"
	fieldParameters   = "provisioningParameters"
	fieldTags         = "tags"
)

// cloudFormationClient is the part of the CloudFormation API used to read
// the parameters of the stack behind a provisioned product: Service Catalog
// has no operation that returns them.
type cloudFormationClient interface {
	DescribeStacks(context.Context, *cfsdk.DescribeStacksInput, ...func(*cfsdk.Options)) (*cfsdk.DescribeStacksOutput, error)
}

func init() {
	configure = func(mgr ctrl.Manager, _ controller.Options) ([]option, []managed.ReconcilerOption, error) {
		var lookups *prometheus.CounterVec
		if awsclient.ManagedResourceMetricsEnabled(svcapitypes.ProvisionedProductGroupVersionKind) {
			if err := metrics.Registry.Register(cacheLookups); err != nil {
				return nil, nil, errors.Wrap(err, errRegisterMetrics)
			}
			lookups = cacheLookups
		}
		c := &customConnector{kube: mgr.GetClient(), usage: awsclient.NewUsageTracker(mgr.GetClient()), caches: newCaches(time.Now, lookups)}
		return nil, []managed.ReconcilerOption{managed.WithTypedExternalConnector[*svcapitypes.ProvisionedProduct](c)}, nil
	}
}

// customConnector replaces the generated connector: the controller needs a
// CloudFormation client besides the Service Catalog one.
type customConnector struct {
	kube   client.Client
	usage  awsclient.Tracker
	caches *caches
}

func (c *customConnector) Connect(ctx context.Context, cr *svcapitypes.ProvisionedProduct) (managed.TypedExternalClient[*svcapitypes.ProvisionedProduct], error) {
	cfg, err := awsclient.GetConfig(ctx, c.kube, c.usage, cr, cr.Spec.ForProvider.Region)
	if err != nil {
		return nil, errors.Wrap(err, errCreateConfig)
	}
	// Both clients are built from the same config, so that they share
	// credentials, region and API options.
	h := newHooks(svcsdk.NewFromConfig(cfg), cfsdk.NewFromConfig(cfg))
	h.caches = c.caches
	return h.external(c.kube), nil
}

// hooks keeps what one reconcile read from AWS: the reconciler calls
// Observe and then Create, Update or Delete on the same external client.
type hooks struct {
	client Client
	cf     cloudFormationClient
	// caches are shared by all reconciles; nil disables them.
	caches *caches

	// lastParameters and lastOutputs are status.atProvider fields that the
	// hooks set, from before Observe replaces status.atProvider with the
	// observed state.
	lastParameters []*svcapitypes.ProvisioningParameter
	lastOutputs    map[string]*svcapitypes.ProvisionedProductOutput
	outputs        []svcsdktypes.RecordOutput
	outputsRead    bool
	records        map[string]*svcsdktypes.RecordDetail
	stack          map[string]string
	stackRead      bool

	// tagsChecked and tagsBlocked are the result of the tag comparison:
	// whether it ran, and whether the tags differ but can't be updated.
	tagsChecked, tagsBlocked bool

	// detail and the desired IDs are what Observe found, for Update.
	detail                              *svcsdktypes.ProvisionedProductDetail
	desiredProductID, desiredArtifactID *string
}

func newHooks(c Client, cf cloudFormationClient) *hooks {
	return &hooks{client: c, cf: cf, records: map[string]*svcsdktypes.RecordDetail{}}
}

func (h *hooks) external(kube client.Client) *external {
	return newExternal(kube, h.client, []option{func(e *external) {
		e.preObserve = h.preObserve
		e.isUpToDate = h.isUpToDate
		e.postObserve = h.postObserve
		e.preCreate = preCreate
		e.preUpdate = h.preUpdate
		e.postUpdate = postUpdate
		e.preDelete = preDelete
	}})
}

func (h *hooks) preObserve(_ context.Context, cr *svcapitypes.ProvisionedProduct, input *svcsdk.DescribeProvisionedProductInput) error {
	input.Name = aws.String(meta.GetExternalName(cr))
	h.lastParameters = copyParameters(cr.Status.AtProvider.LastProvisioningParameters)
	h.lastOutputs = copyOutputs(cr.Status.AtProvider.Outputs)
	return nil
}

// isUpToDate compares the product, the provisioning artifact, the
// provisioning parameters and the tags. While the provisioned product
// changes, AWS rejects updates, so it is up to date. After a failed request
// (ERROR, TAINTED), the spec is compared with that request instead of with
// what runs, so that the request isn't repeated until the spec changes.
func (h *hooks) isUpToDate(ctx context.Context, cr *svcapitypes.ProvisionedProduct, resp *svcsdk.DescribeProvisionedProductOutput) (bool, string, error) {
	// Observe replaced status.atProvider with the describe output, which
	// has no fields set by the hooks. Fill them in now, as postObserve
	// doesn't run if Observe fails after this point, but the reconciler
	// still saves the status.
	d := resp.ProvisionedProductDetail
	at := &cr.Status.AtProvider
	at.ProductID, at.ProvisioningArtifactID = d.ProductId, d.ProvisioningArtifactId
	at.LastProvisioningParameters = h.lastParameters
	at.Outputs = h.lastOutputs

	h.detail = d
	if d.Status == svcsdktypes.ProvisionedProductStatusUnderChange || d.Status == svcsdktypes.ProvisionedProductStatusPlanInProgress {
		return true, "", nil
	}
	diff, err := h.diffProduct(ctx, cr, d)
	if err != nil {
		return false, "", err
	}
	changed, err := h.parametersChanged(ctx, cr, d)
	if err != nil {
		return false, "", err
	}
	if changed {
		diff = append(diff, fieldParameters)
	}
	changed, err = h.tagsChanged(ctx, cr, d)
	if err != nil {
		return false, "", err
	}
	if changed {
		diff = append(diff, fieldTags)
	}
	return len(diff) == 0, compare.Message(diff), nil
}

// diffProduct compares the product and the provisioning artifact of the
// spec, by ID, with what runs if the provisioned product is available,
// otherwise with the last request.
func (h *hooks) diffProduct(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) ([]string, error) {
	productID, artifactID := d.ProductId, d.ProvisioningArtifactId
	if d.Status != svcsdktypes.ProvisionedProductStatusAvailable {
		r, err := h.record(ctx, cr, d.LastProvisioningRecordId)
		if err != nil {
			return nil, err
		}
		if r != nil {
			productID, artifactID = r.ProductId, r.ProvisioningArtifactId
		}
	}
	desiredProductID, desiredArtifactID, err := h.desiredIDs(ctx, cr, productID, artifactID)
	if err != nil {
		return nil, err
	}
	h.desiredProductID, h.desiredArtifactID = desiredProductID, desiredArtifactID
	p := &cr.Spec.ForProvider
	var diff []string
	if desiredProductID != nil && *desiredProductID != aws.ToString(productID) {
		diff = append(diff, nameOrID(p.ProductName, fieldProductName, fieldProductID))
	}
	if desiredArtifactID != nil && *desiredArtifactID != aws.ToString(artifactID) {
		diff = append(diff, nameOrID(p.ProvisioningArtifactName, fieldArtifactName, fieldArtifactID))
	}
	return diff, nil
}

// tagsChanged reports whether the managed tags of the spec differ from
// Service Catalog's tags of the provisioned product, which AWS returns with
// the last provisioning record. Tags matching tagsIgnore, tags starting
// with aws: and the tag-set tag aren't compared; a missing tag-set tag
// isn't a difference.
func (h *hooks) tagsChanged(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) (bool, error) {
	if cr.Spec.ForProvider.Tags == nil {
		return false, nil
	}
	r, err := h.record(ctx, cr, d.LastProvisioningRecordId)
	if err != nil || r == nil {
		return false, err
	}
	h.tagsChecked = true
	if !tagsDiffer(managedTags(cr), recordTags(r), ignoreRules(cr)) {
		return false, nil
	}
	if !h.tagUpdatesAllowed(ctx, cr, d) {
		h.tagsBlocked = true
		return false, nil
	}
	return true, nil
}

// tagUpdatesAllowed reports whether the product allows tag updates, which
// AWS returns as a usage instruction of DescribeProvisioningParameters. If
// that can't be found out, it reports true, so that AWS decides.
func (h *hooks) tagUpdatesAllowed(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) bool {
	pathID, pathName, err := h.launchPath(ctx, cr, d.ProductId)
	if err != nil {
		return true
	}
	key := cacheScope(cr) + "|" + aws.ToString(d.ProductId) + "|" + aws.ToString(pathID) + "|" + aws.ToString(pathName)
	if h.caches != nil {
		if allowed, ok := h.caches.tagUpdates.get(key); ok {
			return allowed
		}
	}
	out, err := h.client.DescribeProvisioningParameters(ctx, &svcsdk.DescribeProvisioningParametersInput{
		ProductId:              d.ProductId,
		ProvisioningArtifactId: d.ProvisioningArtifactId,
		PathId:                 pathID,
		PathName:               pathName,
		AcceptLanguage:         cr.Spec.ForProvider.AcceptLanguage,
	})
	if err != nil {
		return true
	}
	allowed := true
	for _, u := range out.UsageInstructions {
		if aws.ToString(u.Type) == usageTagUpdates {
			allowed = aws.ToString(u.Value) == "ALLOWED"
		}
	}
	if h.caches != nil {
		h.caches.tagUpdates.set(key, allowed)
	}
	return allowed
}

// managedTags returns the tags of the spec without those matching
// tagsIgnore and the tag-set tag.
func managedTags(cr *svcapitypes.ProvisionedProduct) map[string]string {
	rules := ignoreRules(cr)
	m := map[string]string{}
	for _, t := range cr.Spec.ForProvider.Tags {
		if t == nil || aws.ToString(t.Key) == tagSetKey || tags.ShouldIgnore(aws.ToString(t.Key), rules) {
			continue
		}
		m[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return m
}

func recordTags(r *svcsdktypes.RecordDetail) map[string]string {
	m := make(map[string]string, len(r.RecordTags))
	for _, t := range r.RecordTags {
		m[aws.ToString(t.Key)] = aws.ToString(t.Value)
	}
	return m
}

// tagsDiffer reports whether the managed tags differ from the observed
// ones that the controller manages.
func tagsDiffer(managed, observed map[string]string, rules []string) bool {
	n := 0
	for k, v := range observed {
		if k == tagSetKey || awsclient.IsAWSTag(k) || tags.ShouldIgnore(k, rules) {
			continue
		}
		if mv, ok := managed[k]; !ok || mv != v {
			return true
		}
		n++
	}
	return n != len(managed)
}

// tagSetHash returns the value of the tag-set tag for the managed tags.
func tagSetHash(managed map[string]string) string {
	h := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(managed)) {
		h.Write([]byte(k + "=" + managed[k] + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// desiredIDs returns the IDs of the product and the provisioning artifact
// of the spec. Names are looked up with DescribeProduct, so that a product
// that is replaced by one of the same name is followed. A cached result is
// only trusted if it agrees with the current IDs: if a name isn't in it or
// resolves to another ID, the product is described again, as a version
// published, recreated or removed, or a product shared, after the result
// was cached would otherwise be reported as drift or not found until the
// cache expires.
func (h *hooks) desiredIDs(ctx context.Context, cr *svcapitypes.ProvisionedProduct, currentProductID, currentArtifactID *string) (*string, *string, error) {
	p := &cr.Spec.ForProvider
	if err := validateExclusive(p); err != nil {
		return nil, nil, err
	}
	if p.ProductName == nil && p.ProvisioningArtifactName == nil {
		return p.ProductID, p.ProvisioningArtifactID, nil
	}
	// DescribeProvisioningArtifact would be enough for the artifact, but it
	// returns nothing for products of imported portfolios.
	out, cached, err := h.describeProduct(ctx, cr, true)
	if err != nil {
		return nil, nil, err
	}
	productID, artifactID, err := resolveNames(p, out)
	if !cached || (err == nil && !namesChanged(p, productID, artifactID, currentProductID, currentArtifactID)) {
		return productID, artifactID, err
	}
	if out, _, err = h.describeProduct(ctx, cr, false); err != nil {
		return nil, nil, err
	}
	return resolveNames(p, out)
}

// namesChanged reports whether a name of the spec resolves to an ID other
// than the current one.
func namesChanged(p *svcapitypes.ProvisionedProductParameters, productID, artifactID, currentProductID, currentArtifactID *string) bool {
	return (p.ProductName != nil && aws.ToString(productID) != aws.ToString(currentProductID)) ||
		(p.ProvisioningArtifactName != nil && aws.ToString(artifactID) != aws.ToString(currentArtifactID))
}

// resolveNames returns the IDs of the product and the provisioning artifact
// of the spec, with names looked up in out.
func resolveNames(p *svcapitypes.ProvisionedProductParameters, out *svcsdk.DescribeProductOutput) (*string, *string, error) {
	productID, artifactID := p.ProductID, p.ProvisioningArtifactID
	if p.ProductName != nil {
		if out.ProductViewSummary == nil || out.ProductViewSummary.ProductId == nil {
			return nil, nil, errors.Errorf(errProductNotFound, *p.ProductName)
		}
		productID = out.ProductViewSummary.ProductId
	}
	if p.ProvisioningArtifactName != nil {
		i := slices.IndexFunc(out.ProvisioningArtifacts, func(a svcsdktypes.ProvisioningArtifact) bool {
			return aws.ToString(a.Name) == *p.ProvisioningArtifactName
		})
		if i < 0 {
			return nil, nil, errors.Errorf(errArtifactNotFound, *p.ProvisioningArtifactName)
		}
		artifactID = out.ProvisioningArtifacts[i].Id
	}
	return productID, artifactID, nil
}

func nameOrID(name *string, nameField, idField string) string {
	if name != nil {
		return nameField
	}
	return idField
}

// parametersChanged reports whether the provisioning parameters of the spec
// differ from those of the last request or, if the provisioned product is
// available, from those of its CloudFormation stack.
func (h *hooks) parametersChanged(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) (bool, error) {
	desired := parameterMap(cr.Spec.ForProvider.ProvisioningParameters)
	if h.lastParameters != nil && !maps.Equal(desired, parameterMap(h.lastParameters)) {
		return true, nil
	}
	if d.Status != svcsdktypes.ProvisionedProductStatusAvailable {
		return false, nil
	}
	observed, err := h.stackParameters(ctx, cr, d)
	if err != nil || observed == nil {
		return false, err
	}
	for k, v := range desired {
		o, ok := observed[k]
		switch {
		case !ok:
			return true, nil
		case o == noEchoValue:
			// AWS doesn't return the value.
		case strings.TrimSpace(v) != o:
			// CloudFormation trims the values.
			return true, nil
		}
	}
	return false, nil
}

// stackParameters returns the parameters of the CloudFormation stack of the
// provisioned product, or nil if it has no stack, e.g. for stack sets or
// Terraform.
func (h *hooks) stackParameters(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) (map[string]string, error) {
	if h.stackRead {
		return h.stack, nil
	}
	params, err := h.readStackParameters(ctx, cr, d)
	if err != nil {
		return nil, err
	}
	h.stack, h.stackRead = params, true
	return params, nil
}

func (h *hooks) readStackParameters(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) (map[string]string, error) {
	outputs, err := h.getOutputs(ctx, cr, d)
	if err != nil {
		return nil, err
	}
	stackARN := ""
	for _, o := range outputs {
		if aws.ToString(o.OutputKey) == outputStackARN {
			stackARN = aws.ToString(o.OutputValue)
		}
	}
	if stackARN == "" {
		return nil, nil
	}
	out, err := h.cf.DescribeStacks(ctx, &cfsdk.DescribeStacksInput{StackName: aws.String(stackARN)})
	if err != nil {
		return nil, awsclient.Wrap(err, errDescribeStack)
	}
	if len(out.Stacks) == 0 {
		return nil, errors.New(errStackNotFound)
	}
	params := map[string]string{}
	for _, p := range out.Stacks[0].Parameters {
		params[aws.ToString(p.ParameterKey)] = aws.ToString(p.ParameterValue)
	}
	return params, nil
}

func (h *hooks) postObserve(ctx context.Context, cr *svcapitypes.ProvisionedProduct, resp *svcsdk.DescribeProvisionedProductOutput, obs managed.ExternalObservation, err error) (managed.ExternalObservation, error) {
	if err != nil {
		return obs, err
	}
	d := resp.ProvisionedProductDetail
	at := &cr.Status.AtProvider
	at.ProductID = d.ProductId
	at.ProvisioningArtifactID = d.ProvisioningArtifactId
	at.LastProvisioningParameters = h.lastParameters
	if at.LastProvisioningParameters == nil {
		// The reconciler doesn't keep status changes of Create, so the
		// parameters of the create request are recorded here.
		at.LastProvisioningParameters = copyParameters(cr.Spec.ForProvider.ProvisioningParameters)
	}
	if !meta.WasDeleted(cr) {
		outputs, err := h.getOutputs(ctx, cr, d)
		if err != nil {
			return obs, err
		}
		at.Outputs = outputMap(outputs)
	}
	c, err := h.condition(ctx, cr, d)
	if err != nil {
		return obs, err
	}
	cr.SetConditions(c)
	switch {
	case h.tagsBlocked:
		cr.SetConditions(xpv2.Condition{Type: conditionTagsSynced, Status: corev1.ConditionFalse, LastTransitionTime: metav1.Now(), Reason: reasonTagUpdatesNotAllowed, Message: msgTagUpdatesNotAllowed})
	case h.tagsChecked:
		cr.SetConditions(xpv2.Condition{Type: conditionTagsSynced, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Now(), Reason: reasonTagsSynced})
	}
	return obs, nil
}

func (h *hooks) condition(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) (xpv2.Condition, error) {
	switch d.Status {
	case svcsdktypes.ProvisionedProductStatusAvailable:
		return xpv2.Available(), nil
	case svcsdktypes.ProvisionedProductStatusUnderChange:
		r, err := h.record(ctx, cr, d.LastRecordId)
		if err != nil {
			return xpv2.Condition{}, err
		}
		switch {
		case r != nil && aws.ToString(r.RecordType) == recordTypeProvision:
			return xpv2.Creating(), nil
		case r != nil && aws.ToString(r.RecordType) == recordTypeTerminate:
			return xpv2.Deleting(), nil
		default:
			return xpv2.Unavailable().WithMessage(msgUnderChange), nil
		}
	case svcsdktypes.ProvisionedProductStatusPlanInProgress:
		return xpv2.Unavailable().WithMessage(msgPlanInProgress), nil
	case svcsdktypes.ProvisionedProductStatusError, svcsdktypes.ProvisionedProductStatusTainted:
		return xpv2.Unavailable().WithMessage(fmt.Sprintf("the provisioned product has status %s: %s", d.Status, aws.ToString(d.StatusMessage))), nil
	default:
		return xpv2.Unavailable().WithMessage(fmt.Sprintf("the provisioned product has status %s: %s", d.Status, aws.ToString(d.StatusMessage))), nil
	}
}

// describeProduct describes the product of the spec, by ID or name, and
// reports whether the result came from the cache. The result is reused for
// productTTL; with useCache false, AWS is asked and the cache refreshed.
func (h *hooks) describeProduct(ctx context.Context, cr *svcapitypes.ProvisionedProduct, useCache bool) (*svcsdk.DescribeProductOutput, bool, error) {
	p := &cr.Spec.ForProvider
	key := cacheScope(cr) + "|id=" + aws.ToString(p.ProductID) + "|name=" + aws.ToString(p.ProductName)
	if h.caches != nil && useCache {
		if out, ok := h.caches.products.get(key); ok {
			return out, true, nil
		}
	}
	out, err := h.client.DescribeProduct(ctx, &svcsdk.DescribeProductInput{Id: p.ProductID, Name: p.ProductName, AcceptLanguage: p.AcceptLanguage})
	if err != nil {
		return nil, false, awsclient.Wrap(err, errDescribeProduct)
	}
	if h.caches != nil {
		h.caches.products.set(key, out)
	}
	return out, false, nil
}

// record returns the record with the given ID, or nil without an ID.
func (h *hooks) record(ctx context.Context, cr *svcapitypes.ProvisionedProduct, id *string) (*svcsdktypes.RecordDetail, error) {
	if id == nil {
		return nil, nil
	}
	if r, ok := h.records[*id]; ok {
		return r, nil
	}
	key := cacheScope(cr) + "|" + *id
	if h.caches != nil {
		if r, ok := h.caches.records.get(key); ok {
			h.records[*id] = r
			return r, nil
		}
	}
	out, err := h.client.DescribeRecord(ctx, &svcsdk.DescribeRecordInput{Id: id, AcceptLanguage: cr.Spec.ForProvider.AcceptLanguage})
	if err != nil {
		return nil, awsclient.Wrap(err, errDescribeRecord)
	}
	h.records[*id] = out.RecordDetail
	if h.caches != nil && recordCompleted(out.RecordDetail) {
		h.caches.records.set(key, out.RecordDetail)
	}
	return out.RecordDetail, nil
}

// getOutputs returns the outputs of the provisioned product. Without a
// successful provisioning, there are none and AWS returns an error.
func (h *hooks) getOutputs(ctx context.Context, cr *svcapitypes.ProvisionedProduct, d *svcsdktypes.ProvisionedProductDetail) ([]svcsdktypes.RecordOutput, error) {
	if h.outputsRead || d.LastSuccessfulProvisioningRecordId == nil {
		return h.outputs, nil
	}
	// The outputs change only with a new successful provisioning record.
	key := cacheScope(cr) + "|" + aws.ToString(d.Id) + "|" + *d.LastSuccessfulProvisioningRecordId
	if h.caches != nil {
		if outputs, ok := h.caches.outputs.get(key); ok {
			h.outputs, h.outputsRead = outputs, true
			return outputs, nil
		}
	}
	p := svcsdk.NewGetProvisionedProductOutputsPaginator(h.client, &svcsdk.GetProvisionedProductOutputsInput{
		ProvisionedProductId: d.Id,
		AcceptLanguage:       cr.Spec.ForProvider.AcceptLanguage,
	})
	var outputs []svcsdktypes.RecordOutput
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, awsclient.Wrap(err, errGetOutputs)
		}
		outputs = append(outputs, page.Outputs...)
	}
	h.outputs, h.outputsRead = outputs, true
	if h.caches != nil {
		h.caches.outputs.set(key, outputs)
	}
	return outputs, nil
}

// validateExclusive rejects a spec with both the ID and the name of the
// product or of the provisioning artifact, which AWS rejects too.
func validateExclusive(p *svcapitypes.ProvisionedProductParameters) error {
	if p.ProductID != nil && p.ProductName != nil {
		return errors.New(errProductExclusive)
	}
	if p.ProvisioningArtifactID != nil && p.ProvisioningArtifactName != nil {
		return errors.New(errArtifactExclusive)
	}
	return nil
}

func preCreate(_ context.Context, cr *svcapitypes.ProvisionedProduct, input *svcsdk.ProvisionProductInput) error {
	if err := validateExclusive(&cr.Spec.ForProvider); err != nil {
		return err
	}
	input.ProvisionedProductName = aws.String(meta.GetExternalName(cr))
	input.ProvisionToken = aws.String(newToken())
	if cr.Spec.ForProvider.Tags != nil {
		input.Tags = slices.DeleteFunc(input.Tags, func(t svcsdktypes.Tag) bool { return aws.ToString(t.Key) == tagSetKey })
		input.Tags = append(input.Tags, svcsdktypes.Tag{Key: aws.String(tagSetKey), Value: aws.String(tagSetHash(managedTags(cr)))})
	}
	return nil
}

func (h *hooks) preUpdate(ctx context.Context, cr *svcapitypes.ProvisionedProduct, input *svcsdk.UpdateProvisionedProductInput) error {
	input.ProvisionedProductName = aws.String(meta.GetExternalName(cr))
	input.UpdateToken = aws.String(newToken())
	keep, err := h.omittedParameters(ctx, cr)
	if err != nil {
		return err
	}
	for _, k := range keep {
		input.ProvisioningParameters = append(input.ProvisioningParameters, svcsdktypes.UpdateProvisioningParameter{Key: aws.String(k), UsePreviousValue: true})
	}
	switch {
	case h.tagsBlocked:
		// Without tag updates allowed, AWS rejects the whole update if the
		// tags differ; omitted tags stay as they are.
		input.Tags = nil
	case cr.Spec.ForProvider.Tags != nil:
		if input.Tags, err = h.updateTags(ctx, cr); err != nil {
			return err
		}
	}
	return nil
}

// updateTags returns the tags of an update: the managed tags, the tags of
// Service Catalog matching tagsIgnore with their current values, as AWS
// replaces all tags with those of the request, and the tag-set tag if
// Service Catalog has it or the managed tags change. Without the tag-set
// tag and with unchanged tags, AWS doesn't see a tag change, so that the
// update also works without TagUpdatesOnProvisionedProduct.
func (h *hooks) updateTags(ctx context.Context, cr *svcapitypes.ProvisionedProduct) ([]svcsdktypes.Tag, error) {
	observed, err := h.observedTags(ctx, cr)
	if err != nil {
		return nil, err
	}
	managed := managedTags(cr)
	rules := ignoreRules(cr)
	send := maps.Clone(managed)
	for k, v := range observed {
		if k != tagSetKey && !awsclient.IsAWSTag(k) && tags.ShouldIgnore(k, rules) {
			send[k] = v
		}
	}
	if _, ok := observed[tagSetKey]; ok || tagsDiffer(managed, observed, rules) {
		send[tagSetKey] = tagSetHash(managed)
	}
	return tagList(send), nil
}

// observedTags returns Service Catalog's tags of the provisioned product
// that Observe found, from its last provisioning record.
func (h *hooks) observedTags(ctx context.Context, cr *svcapitypes.ProvisionedProduct) (map[string]string, error) {
	if h.detail == nil {
		return map[string]string{}, nil
	}
	r, err := h.record(ctx, cr, h.detail.LastProvisioningRecordId)
	if err != nil || r == nil {
		return map[string]string{}, err
	}
	return recordTags(r), nil
}

// tagList returns the tags sorted by key, or nil for none: an empty list
// would remove the tags of the stack, nil keeps them.
func tagList(m map[string]string) []svcsdktypes.Tag {
	if len(m) == 0 {
		return nil
	}
	out := make([]svcsdktypes.Tag, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, svcsdktypes.Tag{Key: aws.String(k), Value: aws.String(m[k])})
	}
	return out
}

// omittedParameters returns the keys of the stack parameters that the spec
// doesn't set. They are sent with UsePreviousValue, because AWS resets
// parameters that an update omits to their defaults; unset fields aren't
// managed. On a version change, only parameters the new version has are
// kept, as CloudFormation rejects unknown ones.
func (h *hooks) omittedParameters(ctx context.Context, cr *svcapitypes.ProvisionedProduct) ([]string, error) {
	if h.detail == nil {
		return nil, nil
	}
	stack, err := h.stackParameters(ctx, cr, h.detail)
	if err != nil || len(stack) == 0 {
		return nil, err
	}
	p := &cr.Spec.ForProvider
	spec := parameterMap(p.ProvisioningParameters)
	var keys []string
	for k := range stack {
		if _, ok := spec[k]; !ok {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	if a := h.desiredArtifactID; a != nil && *a != aws.ToString(h.detail.ProvisioningArtifactId) {
		if keys, err = h.inVersion(ctx, cr, a, keys); err != nil {
			return nil, err
		}
	}
	slices.Sort(keys)
	return keys, nil
}

// inVersion returns the keys that the parameters of a provisioning artifact
// have.
func (h *hooks) inVersion(ctx context.Context, cr *svcapitypes.ProvisionedProduct, artifactID *string, keys []string) ([]string, error) {
	p := &cr.Spec.ForProvider
	productID := h.desiredProductID
	if productID == nil {
		productID = h.detail.ProductId
	}
	pathID, pathName, err := h.launchPath(ctx, cr, productID)
	if err != nil {
		return nil, err
	}
	out, err := h.client.DescribeProvisioningParameters(ctx, &svcsdk.DescribeProvisioningParametersInput{
		ProductId:              productID,
		ProvisioningArtifactId: artifactID,
		PathId:                 pathID,
		PathName:               pathName,
		AcceptLanguage:         p.AcceptLanguage,
	})
	if err != nil {
		return nil, awsclient.Wrap(err, errDescribeParameters)
	}
	return slices.DeleteFunc(keys, func(k string) bool {
		return !slices.ContainsFunc(out.ProvisioningArtifactParameters, func(ap svcsdktypes.ProvisioningArtifactParameter) bool {
			return aws.ToString(ap.ParameterKey) == k
		})
	}), nil
}

// launchPath returns the launch path for DescribeProvisioningParameters,
// which, unlike ProvisionProduct and UpdateProvisionedProduct, doesn't
// choose one itself: the path of the spec, else the path of the last
// provisioning request if it was for the same product, else the only path
// of the product.
func (h *hooks) launchPath(ctx context.Context, cr *svcapitypes.ProvisionedProduct, productID *string) (*string, *string, error) {
	p := &cr.Spec.ForProvider
	if p.PathID != nil || p.PathName != nil {
		return p.PathID, p.PathName, nil
	}
	r, err := h.record(ctx, cr, h.detail.LastProvisioningRecordId)
	if err != nil {
		return nil, nil, err
	}
	if r != nil && r.PathId != nil && aws.ToString(r.ProductId) == aws.ToString(productID) {
		return r.PathId, nil, nil
	}
	out, err := h.client.ListLaunchPaths(ctx, &svcsdk.ListLaunchPathsInput{ProductId: productID, AcceptLanguage: p.AcceptLanguage})
	if err != nil {
		return nil, nil, awsclient.Wrap(err, errListLaunchPaths)
	}
	if len(out.LaunchPathSummaries) != 1 || out.NextPageToken != nil {
		return nil, nil, errors.New(errLaunchPath)
	}
	return out.LaunchPathSummaries[0].Id, nil, nil
}

func ignoreRules(cr *svcapitypes.ProvisionedProduct) []string {
	rules := make([]string, len(cr.Spec.ForProvider.TagsIgnore))
	for i, r := range cr.Spec.ForProvider.TagsIgnore {
		rules[i] = r.Key
	}
	return rules
}

func postUpdate(_ context.Context, cr *svcapitypes.ProvisionedProduct, _ *svcsdk.UpdateProvisionedProductOutput, upd managed.ExternalUpdate, err error) (managed.ExternalUpdate, error) {
	if err == nil {
		cr.Status.AtProvider.LastProvisioningParameters = copyParameters(cr.Spec.ForProvider.ProvisioningParameters)
	}
	return upd, err
}

func preDelete(_ context.Context, cr *svcapitypes.ProvisionedProduct, input *svcsdk.TerminateProvisionedProductInput) (bool, error) {
	// AWS rejects the request while the provisioned product changes, e.g.
	// while it is already being terminated.
	if aws.ToString(cr.Status.AtProvider.Status) == string(svcsdktypes.ProvisionedProductStatusUnderChange) {
		return true, nil
	}
	input.ProvisionedProductName = aws.String(meta.GetExternalName(cr))
	input.TerminateToken = aws.String(newToken())
	return false, nil
}

// newToken returns an idempotency token for one request.
func newToken() string {
	return uuid.NewString()
}

func copyOutputs(in map[string]*svcapitypes.ProvisionedProductOutput) map[string]*svcapitypes.ProvisionedProductOutput {
	if in == nil {
		return nil
	}
	out := make(map[string]*svcapitypes.ProvisionedProductOutput, len(in))
	for k, v := range in {
		out[k] = v.DeepCopy()
	}
	return out
}

func copyParameters(in []*svcapitypes.ProvisioningParameter) []*svcapitypes.ProvisioningParameter {
	if in == nil {
		return nil
	}
	out := make([]*svcapitypes.ProvisioningParameter, len(in))
	for i, p := range in {
		out[i] = p.DeepCopy()
	}
	return out
}

func parameterMap(in []*svcapitypes.ProvisioningParameter) map[string]string {
	m := make(map[string]string, len(in))
	for _, p := range in {
		if p != nil && p.Key != nil {
			m[*p.Key] = aws.ToString(p.Value)
		}
	}
	return m
}

func outputMap(in []svcsdktypes.RecordOutput) map[string]*svcapitypes.ProvisionedProductOutput {
	if len(in) == 0 {
		return nil
	}
	m := make(map[string]*svcapitypes.ProvisionedProductOutput, len(in))
	for _, o := range in {
		m[aws.ToString(o.OutputKey)] = &svcapitypes.ProvisionedProductOutput{Description: o.Description, OutputValue: o.OutputValue}
	}
	return m
}
