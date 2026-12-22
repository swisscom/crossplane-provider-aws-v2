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

package generator

import (
	"fmt"
	"sort"
	"strings"

	"github.com/aws-controllers-k8s/code-generator/pkg/generate/code"
	ackmodel "github.com/aws-controllers-k8s/code-generator/pkg/model"
)

// Warnings returns mistakes in the generator config of the CRDs that
// compile but generate code that silently does nothing. They are found in
// the ACK model, without rendering templates.
func Warnings(crds []*ackmodel.CRD) ([]string, error) {
	var ws []string
	for _, r := range crds {
		w, err := readSetsNothing(r)
		if err != nil {
			return nil, err
		}
		if w != "" {
			ws = append(ws, w)
		}
		ws = append(ws, unfilledFromFields(r)...)
	}
	return ws, nil
}

// readSetsNothing warns if Generate<Kind> sets no field from the read
// operation, e.g. if a ReadOne output has several members and ACK finds no
// resource shape in it. Observe then fills neither the status nor the
// fields DiffUpdatableParameters compares.
func readSetsNothing(r *ackmodel.CRD) (string, error) {
	op, readMany := readOperation(r)
	if op == nil {
		return "", nil
	}
	opType := ackmodel.OpTypeGet
	if readMany {
		opType = ackmodel.OpTypeList
	}
	src, err := code.SetResource(r.Config(), r, opType, "resp", "cr", 1)
	if err != nil {
		return "", err
	}
	if strings.Contains(src, "cr.Spec.ForProvider.") || strings.Contains(src, "cr.Status.AtProvider.") {
		return "", nil
	}
	w := fmt.Sprintf("%s: Generate%s sets no field from %s", r.Kind, r.Kind, op.ExportedName)
	if out := op.OutputRef.Shape; !readMany && out != nil && len(out.MemberRefs) > 1 {
		members := out.MemberNames()
		sort.Strings(members)
		w += fmt.Sprintf("; its output has several members (%s): ignore all but the resource in ignore.field_paths",
			strings.Join(members, ", "))
	}
	return w, nil
}

// unfilledFromFields warns about fields.<F> with from: whose value no
// operation output sets: ACK fills a field from the output member of the
// same name (after renames), so <F> must be the AWS member name, e.g. Id,
// not ID.
func unfilledFromFields(r *ackmodel.CRD) []string {
	var ws []string
	for name, fc := range r.Config().GetFieldConfigs(r.Names.Original) {
		if fc == nil || fc.From == nil || fc.From.Path == "" {
			continue
		}
		path := fc.From.Path
		member := path[strings.LastIndex(path, ".")+1:]
		if r.Config().GetResourceFieldName(r.Names.Original, fc.From.Operation, member) == name {
			continue
		}
		ws = append(ws, fmt.Sprintf("%s: fields.%s is never set from %s.%s; use the AWS member name %s as the key, or rename it with renames.operations.%s",
			r.Kind, name, fc.From.Operation, path, member, fc.From.Operation))
	}
	sort.Strings(ws)
	return ws
}
