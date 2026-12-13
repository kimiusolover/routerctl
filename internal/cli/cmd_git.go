package cli

import (
	"errors"
	"strings"

	"github.com/example/routerctl/internal/gitops"
	"github.com/spf13/pflag"
)

type gitStatusOptions struct {
	Repo string
}

type gitWriteOptions struct {
	Repo            string
	Message         string
	DryRun          bool
	AIAssistedBy    []string
	ReviewedBy      string
	AutomationActor string
}

func newGitWriteFlagSet(name string) (*pflag.FlagSet, any) {
	opts := &gitWriteOptions{}
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.StringVarP(&opts.Repo, "repo", "r", ".", "Git repository path")
	fs.StringVarP(&opts.Message, "message", "m", "", "Commit message (generated when empty)")
	fs.BoolVarP(&opts.DryRun, "dry-run", "n", false, "Show the generated commit message without changing Git")
	fs.StringArrayVarP(&opts.AIAssistedBy, "ai-assisted-by", "a", nil, "AI system name for AI-Assisted-By (repeatable, e.g. Grok)")
	fs.StringVarP(&opts.ReviewedBy, "reviewed-by", "w", "", "Human reviewer name")
	fs.StringVarP(&opts.AutomationActor, "automation-actor", "t", "", "Automation actor (router-os-bot[bot])")
	return fs, opts
}

func toGitOpsOptions(opts *gitWriteOptions) gitops.Options {
	aiNames := make([]string, 0, len(opts.AIAssistedBy))
	for _, raw := range opts.AIAssistedBy {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			aiNames = append(aiNames, trimmed)
		}
	}
	return gitops.Options{
		Repository: opts.Repo,
		Message:    opts.Message,
		DryRun:     opts.DryRun,
		Trailers: gitops.TrailerOptions{
			AIAssistedBy:    aiNames,
			ReviewedBy:      opts.ReviewedBy,
			AutomationActor: opts.AutomationActor,
		},
	}
}

func gitOperation() *Operation {
	statusMode := &SubMode{
		ID:        "status",
		Short:     's',
		Long:      "status",
		Summary:   "Inspect local Git branch and worktree status",
		UsageLine: "routerctl -Gs [-r <repo>]",
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &gitStatusOptions{}
			fs := pflag.NewFlagSet("routerctl -Gs", pflag.ContinueOnError)
			fs.StringVarP(&opts.Repo, "repo", "r", ".", "Git repository path")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			if len(posArgs) > 0 {
				return errors.New("usage: routerctl -Gs [-r <path>]")
			}
			opts := raw.(*gitStatusOptions)
			status, err := gitops.StatusAt(opts.Repo)
			if err != nil {
				return err
			}
			return printJSON(ctx.Stdout, status)
		},
	}

	commitMode := &SubMode{
		ID:        "commit",
		Short:     'c',
		Long:      "commit",
		Summary:   "Stage local changes and create one Conventional Commit",
		UsageLine: "routerctl -Gc [-r <repo>] [-m <msg>] [-n] [-a <AI>...] [-w <human>] [-t <bot>]",
		NewFlags:  func() (*pflag.FlagSet, any) { return newGitWriteFlagSet("routerctl -Gc") },
		NeedsConfirm: func(raw any) bool {
			opts := raw.(*gitWriteOptions)
			return !opts.DryRun
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			if len(posArgs) > 0 {
				return errors.New("usage: routerctl -Gc [-r <path>] [-m <message>] [-n]")
			}
			opts := raw.(*gitWriteOptions)
			commitMessage, err := gitops.Commit(toGitOpsOptions(opts))
			if err != nil {
				return err
			}
			return printJSON(ctx.Stdout, struct {
				Clean   bool   `json:"clean"`
				DryRun  bool   `json:"dry_run"`
				Message string `json:"message,omitempty"`
			}{
				Clean:   commitMessage == "",
				DryRun:  opts.DryRun,
				Message: commitMessage,
			})
		},
	}

	syncMode := &SubMode{
		ID:        "sync",
		Short:     'y',
		Long:      "sync",
		Summary:   "Commit if needed, pull with rebase, and perform a normal push",
		UsageLine: "routerctl -Gy [-r <repo>] [-m <msg>] [-n] [-a <AI>...] [-w <human>] [-t <bot>]",
		NewFlags:  func() (*pflag.FlagSet, any) { return newGitWriteFlagSet("routerctl -Gy") },
		NeedsConfirm: func(raw any) bool {
			opts := raw.(*gitWriteOptions)
			return !opts.DryRun
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			if len(posArgs) > 0 {
				return errors.New("usage: routerctl -Gy [-r <path>] [-m <message>] [-n]")
			}
			opts := raw.(*gitWriteOptions)
			commitMessage, err := gitops.Sync(toGitOpsOptions(opts))
			if err != nil {
				return err
			}
			return printJSON(ctx.Stdout, struct {
				Synced  bool   `json:"synced"`
				Clean   bool   `json:"clean"`
				DryRun  bool   `json:"dry_run"`
				Message string `json:"message,omitempty"`
			}{
				Synced:  true,
				Clean:   commitMessage == "",
				DryRun:  opts.DryRun,
				Message: commitMessage,
			})
		},
	}

	return &Operation{
		ID:        "git",
		Short:     'G',
		Long:      "git",
		Summary:   "Local Git workflow: status (-s), commit (-c), sync (-y)",
		UsageLine: "routerctl -G -s|-c|-y [options]",
		SubModes:  []*SubMode{statusMode, commitMode, syncMode},
	}
}
