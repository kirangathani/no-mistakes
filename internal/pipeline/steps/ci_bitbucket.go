package steps

import (
	"fmt"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/bitbucket"
	"github.com/kunchenguid/no-mistakes/internal/safeurl"
)

// resolveBitbucketRepoRef parses a Bitbucket repo reference from the upstream
// URL, falling back to the PR URL when the upstream is not a Bitbucket URL.
func resolveBitbucketRepoRef(upstreamURL string, prURL *string) (bitbucket.RepoRef, error) {
	if repo, err := bitbucket.ParseRepoRef(upstreamURL); err == nil {
		return repo, nil
	}
	if prURL != nil && strings.TrimSpace(*prURL) != "" {
		return bitbucket.ParseRepoRef(*prURL)
	}
	return bitbucket.RepoRef{}, fmt.Errorf("resolve Bitbucket repository from upstream %q", safeurl.Redact(upstreamURL))
}
