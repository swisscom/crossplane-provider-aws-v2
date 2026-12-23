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

package fake

import (
	"context"

	cfsdk "github.com/aws/aws-sdk-go-v2/service/cloudformation"
)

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
