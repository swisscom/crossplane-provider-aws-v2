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

// Package fake provides mock Service Catalog and CloudFormation clients for
// tests.
package fake

import (
	"context"

	cfsdk "github.com/aws/aws-sdk-go-v2/service/cloudformation"
	svcsdk "github.com/aws/aws-sdk-go-v2/service/servicecatalog"
)

// MockClient is a mock Service Catalog client. Unset mock functions return
// empty outputs. Each call's input is appended to Calls under the operation
// name.
type MockClient struct {
	MockDescribeProvisionedProduct   func(context.Context, *svcsdk.DescribeProvisionedProductInput) (*svcsdk.DescribeProvisionedProductOutput, error)
	MockProvisionProduct             func(context.Context, *svcsdk.ProvisionProductInput) (*svcsdk.ProvisionProductOutput, error)
	MockUpdateProvisionedProduct     func(context.Context, *svcsdk.UpdateProvisionedProductInput) (*svcsdk.UpdateProvisionedProductOutput, error)
	MockTerminateProvisionedProduct  func(context.Context, *svcsdk.TerminateProvisionedProductInput) (*svcsdk.TerminateProvisionedProductOutput, error)
	MockDescribeProduct              func(context.Context, *svcsdk.DescribeProductInput) (*svcsdk.DescribeProductOutput, error)
	MockDescribeRecord               func(context.Context, *svcsdk.DescribeRecordInput) (*svcsdk.DescribeRecordOutput, error)
	MockGetProvisionedProductOutputs func(context.Context, *svcsdk.GetProvisionedProductOutputsInput) (*svcsdk.GetProvisionedProductOutputsOutput, error)

	Calls map[string][]any
}

func (m *MockClient) record(op string, in any) {
	if m.Calls == nil {
		m.Calls = map[string][]any{}
	}
	m.Calls[op] = append(m.Calls[op], in)
}

// DescribeProvisionedProduct calls MockDescribeProvisionedProduct.
func (m *MockClient) DescribeProvisionedProduct(ctx context.Context, in *svcsdk.DescribeProvisionedProductInput, _ ...func(*svcsdk.Options)) (*svcsdk.DescribeProvisionedProductOutput, error) {
	m.record("DescribeProvisionedProduct", in)
	if m.MockDescribeProvisionedProduct == nil {
		return &svcsdk.DescribeProvisionedProductOutput{}, nil
	}
	return m.MockDescribeProvisionedProduct(ctx, in)
}

// ProvisionProduct calls MockProvisionProduct.
func (m *MockClient) ProvisionProduct(ctx context.Context, in *svcsdk.ProvisionProductInput, _ ...func(*svcsdk.Options)) (*svcsdk.ProvisionProductOutput, error) {
	m.record("ProvisionProduct", in)
	if m.MockProvisionProduct == nil {
		return &svcsdk.ProvisionProductOutput{}, nil
	}
	return m.MockProvisionProduct(ctx, in)
}

// UpdateProvisionedProduct calls MockUpdateProvisionedProduct.
func (m *MockClient) UpdateProvisionedProduct(ctx context.Context, in *svcsdk.UpdateProvisionedProductInput, _ ...func(*svcsdk.Options)) (*svcsdk.UpdateProvisionedProductOutput, error) {
	m.record("UpdateProvisionedProduct", in)
	if m.MockUpdateProvisionedProduct == nil {
		return &svcsdk.UpdateProvisionedProductOutput{}, nil
	}
	return m.MockUpdateProvisionedProduct(ctx, in)
}

// TerminateProvisionedProduct calls MockTerminateProvisionedProduct.
func (m *MockClient) TerminateProvisionedProduct(ctx context.Context, in *svcsdk.TerminateProvisionedProductInput, _ ...func(*svcsdk.Options)) (*svcsdk.TerminateProvisionedProductOutput, error) {
	m.record("TerminateProvisionedProduct", in)
	if m.MockTerminateProvisionedProduct == nil {
		return &svcsdk.TerminateProvisionedProductOutput{}, nil
	}
	return m.MockTerminateProvisionedProduct(ctx, in)
}

// DescribeProduct calls MockDescribeProduct.
func (m *MockClient) DescribeProduct(ctx context.Context, in *svcsdk.DescribeProductInput, _ ...func(*svcsdk.Options)) (*svcsdk.DescribeProductOutput, error) {
	m.record("DescribeProduct", in)
	if m.MockDescribeProduct == nil {
		return &svcsdk.DescribeProductOutput{}, nil
	}
	return m.MockDescribeProduct(ctx, in)
}

// DescribeRecord calls MockDescribeRecord.
func (m *MockClient) DescribeRecord(ctx context.Context, in *svcsdk.DescribeRecordInput, _ ...func(*svcsdk.Options)) (*svcsdk.DescribeRecordOutput, error) {
	m.record("DescribeRecord", in)
	if m.MockDescribeRecord == nil {
		return &svcsdk.DescribeRecordOutput{}, nil
	}
	return m.MockDescribeRecord(ctx, in)
}

// GetProvisionedProductOutputs calls MockGetProvisionedProductOutputs.
func (m *MockClient) GetProvisionedProductOutputs(ctx context.Context, in *svcsdk.GetProvisionedProductOutputsInput, _ ...func(*svcsdk.Options)) (*svcsdk.GetProvisionedProductOutputsOutput, error) {
	m.record("GetProvisionedProductOutputs", in)
	if m.MockGetProvisionedProductOutputs == nil {
		return &svcsdk.GetProvisionedProductOutputsOutput{}, nil
	}
	return m.MockGetProvisionedProductOutputs(ctx, in)
}

// MockCloudFormationClient is a mock CloudFormation client. Unset mock
// functions return empty outputs. Each call's input is appended to Calls
// under the operation name.
type MockCloudFormationClient struct {
	MockDescribeStacks func(context.Context, *cfsdk.DescribeStacksInput) (*cfsdk.DescribeStacksOutput, error)

	Calls map[string][]any
}

// DescribeStacks calls MockDescribeStacks.
func (m *MockCloudFormationClient) DescribeStacks(ctx context.Context, in *cfsdk.DescribeStacksInput, _ ...func(*cfsdk.Options)) (*cfsdk.DescribeStacksOutput, error) {
	if m.Calls == nil {
		m.Calls = map[string][]any{}
	}
	m.Calls["DescribeStacks"] = append(m.Calls["DescribeStacks"], in)
	if m.MockDescribeStacks == nil {
		return &cfsdk.DescribeStacksOutput{}, nil
	}
	return m.MockDescribeStacks(ctx, in)
}
