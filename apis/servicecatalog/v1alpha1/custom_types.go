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

package v1alpha1

// CustomProvisionedProductParameters contains the hand-written fields of ProvisionedProductParameters.
type CustomProvisionedProductParameters struct {
	// TagsIgnore lists tags that are neither compared nor sent on update,
	// e.g. tags that can't be changed after provisioning. They are still
	// sent on create.
	// +optional
	TagsIgnore []TagIgnoreRule `json:"tagsIgnore,omitempty"`
}

// TagIgnoreRule matches tag keys.
type TagIgnoreRule struct {
	// Key is an exact tag key (created-by) or a prefix with a trailing *
	// (team:*).
	// +kubebuilder:validation:Required
	Key string `json:"key"`
}

// CustomProvisionedProductObservation contains the hand-written fields of ProvisionedProductObservation.
type CustomProvisionedProductObservation struct {
	// The identifier of the product the provisioned product currently runs.
	ProductID *string `json:"productID,omitempty"`
	// The identifier of the provisioning artifact (version) the provisioned
	// product currently runs.
	ProvisioningArtifactID *string `json:"provisioningArtifactID,omitempty"`
	// The provisioning parameters of the last successful create or update
	// request of the controller.
	LastProvisioningParameters []*ProvisioningParameter `json:"lastProvisioningParameters,omitempty"`
	// The outputs of the provisioned product, by output key.
	Outputs map[string]*ProvisionedProductOutput `json:"outputs,omitempty"`
}

// ProvisionedProductOutput is an output of a provisioned product, e.g. an
// output of its CloudFormation stack.
type ProvisionedProductOutput struct {
	// The description of the output.
	Description *string `json:"description,omitempty"`
	// The value of the output.
	OutputValue *string `json:"outputValue,omitempty"`
}
