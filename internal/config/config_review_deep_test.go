package config

import (
	"strings"
	"testing"
)

func TestMerge_ReviewDeepDefaults(t *testing.T) {
	got := Merge(&GlobalConfig{}, &RepoConfig{}).Review.Deep
	want := ReviewDeep{Enabled: true, MinFiles: DefaultReviewDeepMinFiles, MinLines: DefaultReviewDeepMinLines, MaxReviewers: DefaultReviewDeepMaxReviewers, MaxParallel: DefaultReviewDeepMaxParallel}
	if got != want {
		t.Fatalf("review.deep defaults = %+v, want %+v", got, want)
	}
	// Every default assignment runs at once (captain, 2026-12-28).
	if got.MaxParallel != 4 || got.MaxParallel != got.MaxReviewers {
		t.Fatalf("default max_parallel = %d, want 4, equal to max_reviewers %d", got.MaxParallel, got.MaxReviewers)
	}
	cfg, err := LoadRepoFromBytes([]byte("review:\n  deep:\n    enabled: false\n    min_files: 10\n    max_reviewers: 2\n    max_parallel: 5\n"))
	if err != nil {
		t.Fatal(err)
	}
	got = Merge(&GlobalConfig{}, cfg).Review.Deep
	if got.Enabled || got.MinFiles != 10 || got.MinLines != DefaultReviewDeepMinLines || got.MaxReviewers != 2 || got.MaxParallel != 2 {
		t.Fatalf("review.deep = %+v, want the set keys, defaults elsewhere, and max_parallel capped at max_reviewers", got)
	}
}

func TestLoadRepoConfig_ReviewDeepBounds(t *testing.T) {
	for _, bad := range []string{"min_files: 0", "min_lines: -1", "max_reviewers: 1", "max_reviewers: 9", "max_parallel: 0", "enabled: sometimes"} {
		if _, err := LoadRepoFromBytes([]byte("review:\n  deep:\n    " + bad + "\n")); err == nil {
			t.Fatalf("review.deep.%s parsed; it must fail the config closed", bad)
		} else if !strings.Contains(bad, "sometimes") && !strings.Contains(err.Error(), "review.deep.") {
			t.Fatalf("review.deep.%s error = %v, want it named", bad, err)
		}
	}
}

// review.deep decides how hard the pushed branch is reviewed, so a pushed
// branch can neither turn it off nor loosen it.
func TestEffectiveRepoConfig_ReviewDeepTrustedOnly(t *testing.T) {
	off := false
	big := 1000
	pushed := &RepoConfig{Review: ReviewRaw{Deep: ReviewDeepRaw{Enabled: &off, MinFiles: &big}}}
	for _, trusted := range []*RepoConfig{{}, nil} {
		for _, allow := range []bool{false, true} {
			got := Merge(&GlobalConfig{}, EffectiveRepoConfig(pushed, trusted, allow)).Review.Deep
			if !got.Enabled || got.MinFiles != DefaultReviewDeepMinFiles {
				t.Fatalf("trusted=%v allow=%v: review.deep = %+v, the pushed block leaked through", trusted != nil, allow, got)
			}
		}
	}
	trusted := &RepoConfig{Review: ReviewRaw{Deep: ReviewDeepRaw{Enabled: &off}}}
	if got := Merge(&GlobalConfig{}, EffectiveRepoConfig(&RepoConfig{}, trusted, false)).Review.Deep; got.Enabled {
		t.Fatal("a trusted review.deep.enabled: false did not reach the resolved config")
	}
}
