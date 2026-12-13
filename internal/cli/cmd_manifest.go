package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/example/routerctl/internal/artifactverify"
	"github.com/example/routerctl/internal/backend"
	githubbackend "github.com/example/routerctl/internal/backend/github"
	nativebackend "github.com/example/routerctl/internal/backend/native"
	"github.com/example/routerctl/internal/firmwaregate"
	"github.com/example/routerctl/internal/manifest"
	"github.com/example/routerctl/internal/planner"
	verifycmd "github.com/example/routerctl/internal/verify"
	"github.com/spf13/pflag"
)

type manifestOpOptions struct {
	File string
}

func newManifestFlagSet(name string) (*pflag.FlagSet, any) {
	opts := &manifestOpOptions{}
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.StringVarP(&opts.File, "file", "f", "", "Device manifest YAML path")
	return fs, opts
}

func inspectOperation() *Operation {
	return &Operation{
		ID:        "inspect",
		Short:     'I',
		Long:      "inspect",
		Summary:   "Inspect a device manifest as JSON",
		UsageLine: "routerctl -I -f <manifest>",
		Complete:  CompleteManifest,
		Prompts:   []PromptSpec{{Label: "Manifest path", Flag: "-f", Required: true}},
		NewFlags:  func() (*pflag.FlagSet, any) { return newManifestFlagSet("routerctl -I") },
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*manifestOpOptions)
			path, err := resolveSingleFile(opts.File, posArgs, "manifest")
			if err != nil {
				return err
			}
			m, err := manifest.Load(path)
			if err != nil {
				return err
			}
			return printJSON(ctx.Stdout, m)
		},
	}
}

func planOperation() *Operation {
	return &Operation{
		ID:        "plan",
		Short:     'P',
		Long:      "plan",
		Summary:   "Create an execution plan from a device manifest",
		UsageLine: "routerctl -P -f <manifest>",
		Complete:  CompleteManifest,
		Prompts:   []PromptSpec{{Label: "Manifest path", Flag: "-f", Required: true}},
		NewFlags:  func() (*pflag.FlagSet, any) { return newManifestFlagSet("routerctl -P") },
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*manifestOpOptions)
			path, err := resolveSingleFile(opts.File, posArgs, "manifest")
			if err != nil {
				return err
			}
			m, err := manifest.Load(path)
			if err != nil {
				return err
			}
			p, err := planner.Create(m)
			if err != nil {
				return err
			}
			return printJSON(ctx.Stdout, p)
		},
	}
}

func buildOperation() *Operation {
	return &Operation{
		ID:        "build",
		Short:     'B',
		Long:      "build",
		Summary:   "Build a firmware artifact using the native backend",
		UsageLine: "routerctl -B -f <manifest>",
		Complete:  CompleteManifest,
		Prompts:   []PromptSpec{{Label: "Manifest path", Flag: "-f", Required: true}},
		NewFlags:  func() (*pflag.FlagSet, any) { return newManifestFlagSet("routerctl -B") },
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*manifestOpOptions)
			path, err := resolveSingleFile(opts.File, posArgs, "manifest")
			if err != nil {
				return err
			}
			return runBuild(ctx, path)
		},
	}
}

func resolveOperation() *Operation {
	return &Operation{
		ID:        "resolve",
		Short:     'S',
		Long:      "resolve",
		Summary:   "Resolve a release artifact from the configured backend",
		UsageLine: "routerctl -S -f <manifest>",
		Complete:  CompleteManifest,
		Prompts:   []PromptSpec{{Label: "Manifest path", Flag: "-f", Required: true}},
		NewFlags:  func() (*pflag.FlagSet, any) { return newManifestFlagSet("routerctl -S") },
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*manifestOpOptions)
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
			if m.Spec.Backend != "github" {
				return fmt.Errorf("resolve: backend %q is not supported", m.Spec.Backend)
			}
			resolver, err := githubbackend.New(githubbackend.Config{
				Repository: m.Spec.GitHub.Repository,
				Tag:        m.Spec.GitHub.Tag,
				Token:      os.Getenv("GITHUB_TOKEN"),
			})
			if err != nil {
				return err
			}
			artifact, err := resolver.Resolve(context.Background(), backend.Request{
				Device: m.Spec.Device,
				Target: m.Spec.Target,
			})
			if err != nil {
				return err
			}
			return printJSON(ctx.Stdout, artifact)
		},
	}
}

func targetOperation() *Operation {
	return &Operation{
		ID:        "target",
		Short:     'T',
		Long:      "target",
		Summary:   "List device manifests under the current directory",
		UsageLine: "routerctl -T",
		NewFlags: func() (*pflag.FlagSet, any) {
			fs := pflag.NewFlagSet("routerctl -T", pflag.ContinueOnError)
			return fs, struct{}{}
		},
		Run: func(ctx *Context, _ any, posArgs []string) error {
			if len(posArgs) > 0 {
				return errors.New("usage: routerctl -T")
			}
			return runTargetList(ctx.Stdout)
		},
	}
}

func workspaceOperation() *Operation {
	return &Operation{
		ID:        "workspace",
		Short:     'W',
		Long:      "workspace",
		Summary:   "Inspect workspace status and next steps",
		UsageLine: "routerctl -W",
		NewFlags: func() (*pflag.FlagSet, any) {
			fs := pflag.NewFlagSet("routerctl -W", pflag.ContinueOnError)
			return fs, struct{}{}
		},
		Run: func(ctx *Context, _ any, posArgs []string) error {
			if len(posArgs) > 0 {
				return errors.New("usage: routerctl -W")
			}
			return runWorkspaceDoctor(ctx.Stdout)
		},
	}
}

func runBuild(ctx *Context, manifestPath string) error {
	m, err := manifest.Load(manifestPath)
	if err != nil {
		return err
	}
	result := verifycmd.Manifest(m)
	if !result.OK {
		return fmt.Errorf("verification failed: %v", result.Errors)
	}
	if m.Spec.Backend != "native" {
		return fmt.Errorf("build: backend %q is not supported", m.Spec.Backend)
	}
	manifestDir, err := filepath.Abs(filepath.Dir(manifestPath))
	if err != nil {
		return fmt.Errorf("build: resolve manifest directory: %w", err)
	}
	repository, err := resolveInside(manifestDir, m.Spec.Build.Repository)
	if err != nil {
		return fmt.Errorf("build: repository: %w", err)
	}
	info, err := os.Stat(repository)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("build: repository is not a directory: %s", repository)
	}
	// This is intentionally before command execution: router-firmware is the
	// authority on whether it is safe to assemble an image for this device.
	if err := firmwaregate.Check(repository, m.Spec.Device); err != nil {
		return err
	}
	output, err := resolveInside(repository, m.Spec.Build.Output)
	if err != nil {
		return fmt.Errorf("build: output: %w", err)
	}
	b, err := nativebackend.New(nativebackend.Config{Command: m.Spec.Build.Command})
	if err != nil {
		return err
	}
	built, err := b.Build(context.Background(), backend.BuildRequest{
		Device: m.Spec.Device, Profile: m.Spec.Build.Profile, WorkspaceRoot: repository, OutputDir: filepath.Dir(output),
	})
	if err != nil {
		return err
	}
	for _, artifact := range built.Artifacts {
		if filepath.Clean(artifact.Path) == output {
			if err := artifactverify.Verify(output, artifact, m.Spec.Artifact.Expected); err != nil {
				return err
			}
			return printJSON(ctx.Stdout, artifact)
		}
	}
	return fmt.Errorf("build: expected output was not produced: %s", output)
}

func resolveInside(root, path string) (string, error) {
	if path == "" || filepath.IsAbs(path) {
		return "", errors.New("must be a non-empty relative path")
	}
	full := filepath.Clean(filepath.Join(root, path))
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("must remain inside its root")
	}
	return full, nil
}

const maxManifestCandidates = 8

// nextSteps is the compact, task-oriented entry point shown when routerctl is
// invoked without a command. It deliberately only suggests routerctl Device
// manifests, rather than every YAML file in a workspace.
func nextSteps(w io.Writer) {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(w, "routerctl: choose a device manifest, then verify it:")
		fmt.Fprintln(w, "  routerctl -V -f <manifest>")
		return
	}
	nextStepsAt(w, root)
}

func nextStepsAt(w io.Writer, root string) {
	candidates := findDeviceManifests(root)
	fmt.Fprintln(w, "routerctl: start by checking a device manifest.")
	if len(candidates) == 0 {
		fmt.Fprintln(w, "No device manifests found below the current directory.")
		fmt.Fprintln(w, "  routerctl -V -f <manifest>")
		fmt.Fprintln(w, "  routerctl -P -f <manifest>")
		fmt.Fprintln(w, "Run `routerctl -h` to see every operation.")
		return
	}

	fmt.Fprintln(w, "Device manifest candidates:")
	for _, candidate := range candidates {
		fmt.Fprintf(w, "  %s (%s)\n", candidate.Path, candidate.Name)
	}
	first := candidates[0].Path
	fmt.Fprintln(w, "Next:")
	fmt.Fprintf(w, "  routerctl -V -f %s  (or: routerctl verify %s)\n", first, first)
	fmt.Fprintf(w, "  routerctl -P -f %s\n", first)
	fmt.Fprintln(w, "Run `routerctl -h` to see every operation.")
}

type manifestCandidate struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

func findDeviceManifests(root string) []manifestCandidate {
	var candidates []manifestCandidate
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if path != root && ignoredManifestDirectory(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		extension := strings.ToLower(filepath.Ext(path))
		if extension != ".yaml" && extension != ".yml" {
			return nil
		}
		m, loadErr := manifest.Load(path)
		if loadErr != nil || m.APIVersion != "routerctl.dev/v1alpha1" || m.Kind != "Device" {
			return nil
		}
		relativePath, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		candidates = append(candidates, manifestCandidate{Path: relativePath, Name: m.Metadata.Name})
		return nil
	})
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Path < candidates[j].Path })
	if len(candidates) > maxManifestCandidates {
		return candidates[:maxManifestCandidates]
	}
	return candidates
}

func ignoredManifestDirectory(name string) bool {
	return strings.HasPrefix(name, ".") || name == "packaging" || name == "vendor" || name == "node_modules"
}

func runTargetList(w io.Writer) error {
	root, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("target list: current directory: %w", err)
	}
	candidates := findDeviceManifests(root)
	if candidates == nil {
		candidates = []manifestCandidate{}
	}
	return printJSON(w, struct {
		Targets []manifestCandidate `json:"targets"`
	}{
		Targets: candidates,
	})
}

func runWorkspaceDoctor(w io.Writer) error {
	root, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("workspace doctor: current directory: %w", err)
	}
	candidates := findDeviceManifests(root)
	if candidates == nil {
		candidates = []manifestCandidate{}
	}
	var next []string
	if len(candidates) > 0 {
		first := candidates[0].Path
		next = []string{
			fmt.Sprintf("routerctl -V -f %s", first),
			fmt.Sprintf("routerctl -P -f %s", first),
		}
	} else {
		next = []string{
			"routerctl -V -f <manifest>",
			"routerctl -P -f <manifest>",
		}
	}
	return printJSON(w, struct {
		Root       string              `json:"root"`
		Candidates []manifestCandidate `json:"candidates"`
		Next       []string            `json:"next"`
	}{
		Root:       root,
		Candidates: candidates,
		Next:       next,
	})
}
