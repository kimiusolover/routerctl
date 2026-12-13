package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/example/routerctl/internal/gitops"
	"github.com/example/routerctl/internal/manifest"
	"github.com/example/routerctl/internal/releaseverify"
	verifycmd "github.com/example/routerctl/internal/verify"
	"github.com/spf13/pflag"
)

type verifyManifestOptions struct {
	File string
}

type verifyCommitOptions struct {
	Repo    string
	Profile string
}

type verifyReleaseOptions struct {
	Manifest   string
	Checksums  string
	Provenance string
}

func verifyOperation() *Operation {
	defaultManifest := &SubMode{
		ID:        "manifest",
		Summary:   "Verify a device manifest YAML",
		UsageLine: "routerctl -V -f <manifest>",
		Complete:  CompleteManifest,
		Prompts:   []PromptSpec{{Label: "Manifest path", Flag: "-f", Required: true}},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &verifyManifestOptions{}
			fs := pflag.NewFlagSet("routerctl -V", pflag.ContinueOnError)
			fs.StringVarP(&opts.File, "file", "f", "", "Device manifest YAML path")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*verifyManifestOptions)
			path, err := resolveSingleFile(opts.File, posArgs, "manifest")
			if err != nil {
				return err
			}
			m, err := manifest.Load(path)
			if err != nil {
				return err
			}
			result := verifycmd.Manifest(m)
			if !result.OK {
				return fmt.Errorf("verification failed: %v", result.Errors)
			}
			return printJSON(ctx.Stdout, struct {
				OK       bool   `json:"ok"`
				Manifest string `json:"manifest"`
			}{
				OK:       true,
				Manifest: path,
			})
		},
	}

	commitMode := &SubMode{
		ID:        "commit",
		Short:     'c',
		Long:      "commit",
		Summary:   "Verify Git commit trailers against repository policy",
		UsageLine: "routerctl -Vc [-r <repo>] [-p <profile>] [<revision>]",
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &verifyCommitOptions{}
			fs := pflag.NewFlagSet("routerctl -Vc", pflag.ContinueOnError)
			fs.StringVarP(&opts.Repo, "repo", "r", ".", "Git repository path")
			fs.StringVarP(&opts.Profile, "profile", "p", "", "Repository trailer policy profile (e.g. policy-source, firmware, integration, infrastructure, upstream, package, regulatory)")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*verifyCommitOptions)
			if len(posArgs) > 1 {
				return errors.New("usage: routerctl -Vc [-r <path>] [-p <profile>] [<revision>]")
			}
			revision := "HEAD"
			if len(posArgs) == 1 {
				revision = posArgs[0]
			}
			result, err := gitops.VerifyCommitWithProfile(opts.Repo, revision, opts.Profile)
			if err != nil {
				return err
			}
			for _, warning := range result.Warnings {
				fmt.Fprintf(ctx.Stderr, "WARN: %s\n", warning)
			}
			if !result.OK() {
				return fmt.Errorf("commit verification failed: %v", result.Errors)
			}
			warnings := result.Warnings
			if warnings == nil {
				warnings = []string{}
			}
			return printJSON(ctx.Stdout, struct {
				OK             bool     `json:"ok"`
				Repo           string   `json:"repo"`
				Revision       string   `json:"revision"`
				Profile        string   `json:"profile,omitempty"`
				ReviewRequired bool     `json:"review_required"`
				Warnings       []string `json:"warnings"`
			}{
				OK:             true,
				Repo:           opts.Repo,
				Revision:       revision,
				Profile:        opts.Profile,
				ReviewRequired: result.ReviewRequired,
				Warnings:       warnings,
			})
		},
	}

	releaseMode := &SubMode{
		ID:        "release",
		Short:     'l',
		Long:      "release",
		Summary:   "Verify release metadata across manifest, SHA256SUMS, and provenance",
		UsageLine: "routerctl -Vl -m <manifest.json> -s <SHA256SUMS> -p <provenance.json>",
		Prompts: []PromptSpec{
			{Label: "Manifest JSON path", Flag: "-m", Required: true},
			{Label: "SHA256SUMS path", Flag: "-s", Required: true},
			{Label: "Provenance JSON path", Flag: "-p", Required: true},
		},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &verifyReleaseOptions{}
			fs := pflag.NewFlagSet("routerctl -Vl", pflag.ContinueOnError)
			fs.StringVarP(&opts.Manifest, "manifest", "m", "", "Release manifest.json path")
			fs.StringVarP(&opts.Checksums, "checksums", "s", "", "Release SHA256SUMS path")
			fs.StringVarP(&opts.Provenance, "provenance", "p", "", "Release in-toto provenance.json path")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*verifyReleaseOptions)
			manifestPath, sumsPath, provPath, err := resolveReleaseInputs(opts, posArgs)
			if err != nil {
				return err
			}
			if err := releaseverify.Verify(manifestPath, sumsPath, provPath); err != nil {
				return err
			}
			return printJSON(ctx.Stdout, struct {
				OK         bool   `json:"ok"`
				Manifest   string `json:"manifest"`
				Checksums  string `json:"checksums"`
				Provenance string `json:"provenance"`
			}{
				OK:         true,
				Manifest:   manifestPath,
				Checksums:  sumsPath,
				Provenance: provPath,
			})
		},
	}

	return &Operation{
		ID:             "verify",
		Short:          'V',
		Long:           "verify",
		Summary:        "Verify a manifest, commit (-c), or release (-l)",
		UsageLine:      "routerctl -V [-c|-l] [options] [args]",
		DefaultSubMode: defaultManifest,
		SubModes:       []*SubMode{commitMode, releaseMode},
	}
}

func resolveReleaseInputs(opts *verifyReleaseOptions, posArgs []string) (string, string, string, error) {
	hasFlags := strings.TrimSpace(opts.Manifest) != "" || strings.TrimSpace(opts.Checksums) != "" || strings.TrimSpace(opts.Provenance) != ""
	if hasFlags && len(posArgs) > 0 {
		return "", "", "", errors.New("verify release: specify inputs either with -m/-s/-p options or as 3 positional arguments, not both")
	}
	if hasFlags {
		if strings.TrimSpace(opts.Manifest) == "" || strings.TrimSpace(opts.Checksums) == "" || strings.TrimSpace(opts.Provenance) == "" {
			return "", "", "", errors.New("usage: routerctl -Vl -m <manifest.json> -s <SHA256SUMS> -p <provenance.json>")
		}
		return opts.Manifest, opts.Checksums, opts.Provenance, nil
	}
	if len(posArgs) == 3 {
		return posArgs[0], posArgs[1], posArgs[2], nil
	}
	return "", "", "", errors.New("usage: routerctl -Vl -m <manifest.json> -s <SHA256SUMS> -p <provenance.json>")
}
