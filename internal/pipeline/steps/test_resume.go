package steps

import (
	"path"
	"strings"

	"github.com/kunchenguid/no-mistakes/internal/docsguard"
	"github.com/kunchenguid/no-mistakes/internal/pipeline"
)

// fixCommitFiles lists the files the coding agent's fix commit(s) changed:
// everything between the head the resumed run validated and this head.
func fixCommitFiles(sctx *pipeline.StepContext) ([]string, error) {
	out, err := stepGitRunRaw(sctx, "diff", "--name-only", "-z", "--no-renames", sctx.Resume.PrevHead+".."+sctx.Run.HeadSHA)
	if err != nil {
		return nil, err
	}
	return changedPathList(out), nil
}

// fixCommitProductFiles is the subset of the fix commit's files that can
// change behavior: not documentation, and not a whitespace-only edit - except
// in a file where whitespace is syntax (Python, YAML, Makefiles), which always
// counts.
func fixCommitProductFiles(sctx *pipeline.StepContext, files []string) []string {
	var product []string
	for _, file := range files {
		if docsguard.IsDocFile(file) {
			continue
		}
		if !whitespaceSignificant(file) {
			if _, err := stepGitRun(sctx, "diff", "--quiet", "-w", sctx.Resume.PrevHead, sctx.Run.HeadSHA, "--", file); err == nil {
				continue
			}
		}
		product = append(product, file)
	}
	return product
}

func whitespaceSignificant(file string) bool {
	base := strings.ToLower(path.Base(file))
	switch strings.ToLower(path.Ext(file)) {
	case ".py", ".pyi", ".yaml", ".yml", ".mk":
		return true
	}
	return base == "makefile" || base == "gnumakefile"
}
