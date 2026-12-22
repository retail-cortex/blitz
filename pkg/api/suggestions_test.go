// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReflectionSuggested(t *testing.T) {
	tests := []struct {
		name string
		r    Reflection
		want Suggestion
		ok   bool
	}{
		{"nothing to learn", Reflection{}, Suggestion{}, false},
		{"below the threshold", Reflection{Patterns: 4, Score: 4, Threshold: 5}, Suggestion{}, false},
		{"at the threshold", Reflection{Patterns: 3, Score: 5, Threshold: 5}, Suggestion{Kind: SuggestReflect, Count: 3}, true},
		{"turned off", Reflection{Patterns: 9, Score: 12}, Suggestion{}, false},
		{"proposals first", Reflection{Patterns: 9, Proposals: 2}, Suggestion{Kind: SuggestReflectReview, Count: 2}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.r.Suggested()
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}
