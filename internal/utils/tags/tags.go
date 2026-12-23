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

// Package tags contains helpers for the tags of managed resources.
package tags

import "strings"

// ShouldIgnore reports whether a tag key matches one of the rules of a
// tagsIgnore field: an exact key (c7n:policy) or a prefix with a trailing *
// (c7n:*). Empty rules and a bare * match nothing, so that a rule can't
// ignore all tags.
func ShouldIgnore(key string, rules []string) bool {
	for _, r := range rules {
		if prefix, ok := strings.CutSuffix(r, "*"); ok {
			if prefix != "" && strings.HasPrefix(key, prefix) {
				return true
			}
			continue
		}
		if r != "" && key == r {
			return true
		}
	}
	return false
}
