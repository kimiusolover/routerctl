package cli

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/pflag"
)

type CompleteKind int

const (
	CompleteNone CompleteKind = iota
	CompleteManifest
)

type PromptSpec struct {
	Label    string
	Flag     string // empty means positional argument
	Required bool
}

// SubMode represents a mutually-exclusive mode under a grouped operation
// (such as -G -s/-c/-y or -R -m/-v/-d/-e/-p/-b/-x/-k).
type SubMode struct {
	ID           string
	Short        byte
	Long         string
	Summary      string
	UsageLine    string
	Complete     CompleteKind
	Prompts      []PromptSpec
	NewFlags     func() (*pflag.FlagSet, any)
	NeedsConfirm func(opts any) bool
	Run          func(ctx *Context, opts any, posArgs []string) error
}

// Operation represents a top-level Rule B uppercase operation (-I, -P, -B, -S, -V, -G, -R, -T, -W).
type Operation struct {
	ID             string
	Short          byte // uppercase A-Z
	Long           string
	Summary        string
	UsageLine      string
	Complete       CompleteKind
	Prompts        []PromptSpec
	SubModes       []*SubMode
	DefaultSubMode *SubMode // used when no submode flag is given (e.g., -V manifest verify)
	NewFlags       func() (*pflag.FlagSet, any)
	NeedsConfirm   func(opts any) bool
	Run            func(ctx *Context, opts any, posArgs []string) error
}

type preparedCommand struct {
	op       *Operation
	sub      *SubMode
	fs       *pflag.FlagSet
	opts     any
	posArgs  []string
	helpOnly bool
	global   string // "help", "version", "interactive"
}

func (p *preparedCommand) NeedsConfirm() bool {
	if p.helpOnly || p.global != "" {
		return false
	}
	if p.sub != nil && p.sub.NeedsConfirm != nil {
		return p.sub.NeedsConfirm(p.opts)
	}
	if p.op != nil && p.op.NeedsConfirm != nil {
		return p.op.NeedsConfirm(p.opts)
	}
	return false
}

type Registry struct {
	ops     []*Operation
	byID    map[string]*Operation
	byShort map[byte]*Operation
	byLong  map[string]*Operation

	// Cached sets of value-taking flags across all operations so the
	// order-independent scanner never misinterprets an option value (e.g.
	// `-m "-B"` or `-m "-s"`) as an operation or submode.
	allValueShorts map[byte]bool
	allValueLongs  map[string]bool
}

func defaultRegistry() *Registry {
	ops := []*Operation{
		inspectOperation(),
		planOperation(),
		buildOperation(),
		resolveOperation(),
		verifyOperation(),
		gitOperation(),
		regulatoryOperation(),
		targetOperation(),
		workspaceOperation(),
	}
	return newRegistry(ops)
}

func newRegistry(ops []*Operation) *Registry {
	r := &Registry{
		ops:            ops,
		byID:           make(map[string]*Operation, len(ops)),
		byShort:        make(map[byte]*Operation, len(ops)),
		byLong:         make(map[string]*Operation, len(ops)),
		allValueShorts: make(map[byte]bool),
		allValueLongs:  make(map[string]bool),
	}
	for _, op := range ops {
		r.byID[op.ID] = op
		if op.Short != 0 {
			r.byShort[op.Short] = op
		}
		if op.Long != "" {
			r.byLong[op.Long] = op
		}
		collectValueFlagsFromOp(op, r.allValueShorts, r.allValueLongs)
	}
	return r
}

func collectValueFlagsFromOp(op *Operation, shorts map[byte]bool, longs map[string]bool) {
	addFS := func(newFS func() (*pflag.FlagSet, any)) {
		if newFS == nil {
			return
		}
		fs, _ := newFS()
		fs.VisitAll(func(f *pflag.Flag) {
			if f.Value.Type() == "bool" {
				return
			}
			longs[f.Name] = true
			if len(f.Shorthand) == 1 {
				shorts[f.Shorthand[0]] = true
			}
		})
	}
	addFS(op.NewFlags)
	if op.DefaultSubMode != nil {
		addFS(op.DefaultSubMode.NewFlags)
	}
	for _, sm := range op.SubModes {
		addFS(sm.NewFlags)
	}
}

func (r *Registry) Execute(ctx *Context, args []string) error {
	prep, err := r.Prepare(args)
	if err != nil {
		return err
	}
	return r.RunPrepared(ctx, prep)
}

func (r *Registry) RunPrepared(ctx *Context, prep *preparedCommand) error {
	switch prep.global {
	case "help":
		r.WriteRootUsage(ctx.Stdout)
		return nil
	case "version":
		fmt.Fprintf(ctx.Stdout, "routerctl %s (commit=%s date=%s)\n", ctx.Info.Version, ctx.Info.Commit, ctx.Info.Date)
		return nil
	case "interactive":
		return runInteractive(ctx.Stdin, ctx.Stdout, ctx.Info)
	}

	if prep.helpOnly {
		if prep.sub != nil {
			r.WriteSubModeUsage(ctx.Stdout, prep.op, prep.sub)
		} else {
			r.WriteOperationUsage(ctx.Stdout, prep.op)
		}
		return nil
	}

	if prep.sub != nil {
		return prep.sub.Run(ctx, prep.opts, prep.posArgs)
	}
	return prep.op.Run(ctx, prep.opts, prep.posArgs)
}

// Prepare resolves an argument vector into a parsed, ready-to-run command without
// mutating any global flag state.
func (r *Registry) Prepare(args []string) (*preparedCommand, error) {
	if len(args) == 0 {
		return &preparedCommand{global: "help"}, nil
	}

	// Stage 0: Legacy subcommand compatibility layer when the first token does not start with '-'.
	if !strings.HasPrefix(args[0], "-") {
		return r.prepareLegacy(args)
	}

	// Stage 1: Rule B uppercase operation extraction (order-independent).
	op, rest, err := r.extractOperation(args)
	if err != nil {
		return nil, err
	}
	if op == nil {
		return r.resolveGlobalFlags(rest)
	}

	// Stage 2: Submode extraction (if applicable) and scoped FlagSet parsing.
	return r.prepareOperation(op, nil, rest)
}

func (r *Registry) resolveGlobalFlags(args []string) (*preparedCommand, error) {
	if len(args) == 0 {
		return &preparedCommand{global: "help"}, nil
	}
	if len(args) == 1 {
		switch args[0] {
		case "-h", "--help":
			return &preparedCommand{global: "help"}, nil
		case "-v", "--version":
			return &preparedCommand{global: "version"}, nil
		case "-i", "--interactive":
			return &preparedCommand{global: "interactive"}, nil
		}
	}
	return nil, fmt.Errorf("unknown option %q (specify an operation such as -B, -V, -G, -R; run `routerctl -h`)", args[0])
}

// extractOperation scans args before "--" for a single Rule B uppercase operation
// (-A..-Z or --<operation>), supporting bundled shorthands like -Bf or -Gcn.
func (r *Registry) extractOperation(args []string) (*Operation, []string, error) {
	var found *Operation
	rest := make([]string, 0, len(args))
	afterTerminator := false
	skipNextValue := false

	for _, tok := range args {
		if afterTerminator {
			rest = append(rest, tok)
			continue
		}
		if skipNextValue {
			rest = append(rest, tok)
			skipNextValue = false
			continue
		}
		if tok == "--" {
			afterTerminator = true
			rest = append(rest, tok)
			continue
		}

		// Long operation flag: --build, --verify, --git, --regulatory, ...
		if strings.HasPrefix(tok, "--") {
			if !strings.Contains(tok, "=") {
				name := strings.TrimPrefix(tok, "--")
				if op, ok := r.byLong[name]; ok {
					if found != nil {
						return nil, nil, fmt.Errorf("only one operation may be specified (-%c, -%c)", found.Short, op.Short)
					}
					found = op
					continue
				}
				if r.allValueLongs[name] {
					skipNextValue = true
				}
			}
			rest = append(rest, tok)
			continue
		}

		// Short flag token starting with an uppercase letter: -B, -Bf, -Gcn, -Rx.
		// Tokens starting with a lowercase letter (e.g. -fB, -mFix) belong to modifiers.
		if len(tok) >= 2 && tok[0] == '-' && tok[1] >= 'A' && tok[1] <= 'Z' {
			op, ok := r.byShort[tok[1]]
			if !ok {
				return nil, nil, fmt.Errorf("unknown operation -%c (run `routerctl -h`)", tok[1])
			}
			if found != nil {
				return nil, nil, fmt.Errorf("only one operation may be specified (-%c, -%c)", found.Short, op.Short)
			}
			found = op
			if len(tok) > 2 {
				tail := "-" + tok[2:]
				rest = append(rest, tail)
				if tailExpectsNextValue(tok[2:], r.allValueShorts) {
					skipNextValue = true
				}
			}
			continue
		}

		if len(tok) >= 2 && tok[0] == '-' && tailExpectsNextValue(tok[1:], r.allValueShorts) {
			skipNextValue = true
		}
		rest = append(rest, tok)
	}

	return found, rest, nil
}

// tailExpectsNextValue reports whether a short option cluster (without leading '-')
// ends with a value-taking flag whose value must come from the next argv token.
func tailExpectsNextValue(cluster string, valueShorts map[byte]bool) bool {
	if strings.Contains(cluster, "=") {
		return false
	}
	for i := 0; i < len(cluster); i++ {
		ch := cluster[i]
		if valueShorts[ch] {
			// If value is attached (e.g. -fdevice.yaml), it does not consume the next token.
			return i == len(cluster)-1
		}
	}
	return false
}

func (r *Registry) prepareOperation(op *Operation, forcedSub *SubMode, rest []string) (*preparedCommand, error) {
	if len(op.SubModes) == 0 && op.DefaultSubMode == nil {
		return r.parseLeaf(op, nil, op.NewFlags, rest)
	}

	sub := forcedSub
	remaining := rest
	if sub == nil {
		var err error
		sub, remaining, err = extractSubMode(op, rest)
		if err != nil {
			return nil, err
		}
	}

	if sub == nil {
		if hasHelpToken(remaining) {
			return &preparedCommand{op: op, helpOnly: true}, nil
		}
		if op.DefaultSubMode != nil {
			sub = op.DefaultSubMode
		} else {
			return nil, fmt.Errorf("-%c (--%s) requires a mode option (run `routerctl -%c -h`)", op.Short, op.Long, op.Short)
		}
	}

	return r.parseLeaf(op, sub, sub.NewFlags, remaining)
}

func extractSubMode(op *Operation, args []string) (*SubMode, []string, error) {
	byShort := make(map[byte]*SubMode, len(op.SubModes))
	byLong := make(map[string]*SubMode, len(op.SubModes))
	for _, sm := range op.SubModes {
		if sm.Short != 0 {
			byShort[sm.Short] = sm
		}
		if sm.Long != "" {
			byLong[sm.Long] = sm
		}
	}

	valueShorts := make(map[byte]bool)
	valueLongs := make(map[string]bool)
	collectValueFlagsFromOp(op, valueShorts, valueLongs)

	var found *SubMode
	rest := make([]string, 0, len(args))
	afterTerminator := false
	skipNextValue := false

	for _, tok := range args {
		if afterTerminator {
			rest = append(rest, tok)
			continue
		}
		if skipNextValue {
			rest = append(rest, tok)
			skipNextValue = false
			continue
		}
		if tok == "--" {
			afterTerminator = true
			rest = append(rest, tok)
			continue
		}

		if strings.HasPrefix(tok, "--") {
			if !strings.Contains(tok, "=") {
				name := strings.TrimPrefix(tok, "--")
				if sm, ok := byLong[name]; ok {
					if found != nil {
						return nil, nil, fmt.Errorf("only one mode may be specified for -%c (-%c, -%c)", op.Short, found.Short, sm.Short)
					}
					found = sm
					continue
				}
				if valueLongs[name] {
					skipNextValue = true
				}
			}
			rest = append(rest, tok)
			continue
		}

		if len(tok) >= 2 && tok[0] == '-' {
			// Scan short cluster until the first value-taking option; anything
			// attached after a value-taking option is its argument value.
			var kept strings.Builder
			for i := 1; i < len(tok); i++ {
				ch := tok[i]
				if sm, ok := byShort[ch]; ok {
					if found != nil {
						return nil, nil, fmt.Errorf("only one mode may be specified for -%c (-%c, -%c)", op.Short, found.Short, sm.Short)
					}
					found = sm
					continue
				}
				kept.WriteByte(ch)
				if valueShorts[ch] {
					if i == len(tok)-1 {
						skipNextValue = true
					} else {
						kept.WriteString(tok[i+1:])
					}
					break
				}
			}
			if kept.Len() > 0 {
				rest = append(rest, "-"+kept.String())
			}
			continue
		}

		rest = append(rest, tok)
	}

	return found, rest, nil
}

func hasHelpToken(args []string) bool {
	for _, tok := range args {
		if tok == "--" {
			return false
		}
		if tok == "-h" || tok == "--help" {
			return true
		}
		if len(tok) > 2 && tok[0] == '-' && tok[1] != '-' && strings.ContainsRune(tok[1:], 'h') {
			return true
		}
	}
	return false
}

func (r *Registry) parseLeaf(op *Operation, sub *SubMode, newFlags func() (*pflag.FlagSet, any), rest []string) (*preparedCommand, error) {
	fs, opts := newFlags()
	fs.SetOutput(io.Discard)
	fs.SortFlags = false

	if err := fs.Parse(rest); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return &preparedCommand{op: op, sub: sub, fs: fs, opts: opts, helpOnly: true}, nil
		}
		return nil, err
	}
	return &preparedCommand{
		op:      op,
		sub:     sub,
		fs:      fs,
		opts:    opts,
		posArgs: fs.Args(),
	}, nil
}

// prepareLegacy maps historical subcommand invocations (including the CI
// contract `routerctl verify commit --repo . --profile <profile> <rev>`) onto
// the Rule B operations without breaking existing callers.
func (r *Registry) prepareLegacy(args []string) (*preparedCommand, error) {
	switch args[0] {
	case "interactive":
		return &preparedCommand{global: "interactive"}, nil
	case "help":
		return &preparedCommand{global: "help"}, nil
	case "version":
		return &preparedCommand{global: "version"}, nil
	case "inspect":
		return r.prepareOperation(r.byID["inspect"], nil, args[1:])
	case "plan":
		return r.prepareOperation(r.byID["plan"], nil, args[1:])
	case "build":
		return r.prepareOperation(r.byID["build"], nil, args[1:])
	case "resolve":
		return r.prepareOperation(r.byID["resolve"], nil, args[1:])
	case "verify-release":
		op := r.byID["verify"]
		return r.prepareOperation(op, findSubMode(op, "release"), args[1:])
	case "verify", "check":
		op := r.byID["verify"]
		if len(args) >= 2 && args[1] == "commit" {
			return r.prepareOperation(op, findSubMode(op, "commit"), args[2:])
		}
		return r.prepareOperation(op, op.DefaultSubMode, args[1:])
	case "release":
		if len(args) < 2 {
			return nil, errors.New("usage: routerctl -S -f <manifest> | routerctl -Vl -m <manifest.json> -s <SHA256SUMS> -p <provenance.json>")
		}
		switch args[1] {
		case "resolve":
			return r.prepareOperation(r.byID["resolve"], nil, args[2:])
		case "verify":
			op := r.byID["verify"]
			return r.prepareOperation(op, findSubMode(op, "release"), args[2:])
		default:
			return nil, fmt.Errorf("unknown release command %q", args[1])
		}
	case "git", "repo":
		op := r.byID["git"]
		if len(args) < 2 {
			return nil, errors.New("usage: routerctl -G -s|-c|-y [options] (or: routerctl git status|commit|sync [options])")
		}
		switch args[1] {
		case "status":
			return r.prepareOperation(op, findSubMode(op, "status"), args[2:])
		case "commit":
			return r.prepareOperation(op, findSubMode(op, "commit"), args[2:])
		case "sync":
			return r.prepareOperation(op, findSubMode(op, "sync"), args[2:])
		default:
			return nil, fmt.Errorf("unknown git command %q", args[1])
		}
	case "regulatory", "compliance":
		return r.prepareLegacyRegulatory(args[1:])
	case "target":
		if len(args) != 2 || args[1] != "list" {
			return nil, errors.New("usage: routerctl -T (or: routerctl target list)")
		}
		return r.prepareOperation(r.byID["target"], nil, nil)
	case "workspace":
		if len(args) != 2 || args[1] != "doctor" {
			return nil, errors.New("usage: routerctl -W (or: routerctl workspace doctor)")
		}
		return r.prepareOperation(r.byID["workspace"], nil, nil)
	default:
		return nil, fmt.Errorf("unknown command %q (run `routerctl -h`)", args[0])
	}
}

func (r *Registry) prepareLegacyRegulatory(args []string) (*preparedCommand, error) {
	op := r.byID["regulatory"]
	if len(args) == 0 {
		return nil, errors.New("usage: routerctl -R -m|-v|-d|-e|-p|-b|-x|-k [options] (run `routerctl -R -h`)")
	}
	switch args[0] {
	case "import":
		if len(args) < 2 {
			return nil, errors.New("usage: routerctl -Rm [-a mic] -f <document> | --bundle <bundle.json>")
		}
		rest := append([]string{"--authority", args[1]}, args[2:]...)
		return r.prepareOperation(op, findSubMode(op, "import"), rest)
	case "validate":
		return r.prepareOperation(op, findSubMode(op, "validate"), args[1:])
	case "derive":
		return r.prepareOperation(op, findSubMode(op, "derive"), args[1:])
	case "explain":
		return r.prepareOperation(op, findSubMode(op, "explain"), args[1:])
	case "profile":
		if len(args) >= 2 && args[1] == "check" {
			return r.prepareOperation(op, findSubMode(op, "profile-check"), args[2:])
		}
	case "bundle":
		if len(args) >= 2 && args[1] == "create" {
			return r.prepareOperation(op, findSubMode(op, "bundle-create"), args[2:])
		}
	case "label":
		if len(args) >= 2 && args[1] == "extract" {
			return r.prepareOperation(op, findSubMode(op, "label-extract"), args[2:])
		}
		if len(args) >= 2 && args[1] == "verify" {
			return r.prepareOperation(op, findSubMode(op, "label-verify"), args[2:])
		}
	}
	return nil, errors.New("usage: routerctl -R -m|-v|-d|-e|-p|-b|-x|-k [options] (run `routerctl -R -h`)")
}

func findSubMode(op *Operation, id string) *SubMode {
	for _, sm := range op.SubModes {
		if sm.ID == id {
			return sm
		}
	}
	return nil
}

func (r *Registry) WriteRootUsage(w io.Writer) {
	fmt.Fprintln(w, "routerctl - router OS host-side orchestrator")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  routerctl <operation> [options] [args]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Operations (uppercase short flags; order-independent):")
	for _, op := range r.ops {
		fmt.Fprintf(w, "  -%c, --%-12s %s\n", op.Short, op.Long, op.Summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Global:")
	fmt.Fprintln(w, "  -i, --interactive  Start interactive shell (default when invoked on a TTY)")
	fmt.Fprintln(w, "  -v, --version      Show version information")
	fmt.Fprintln(w, "  -h, --help         Show help (combine with an operation, e.g. `routerctl -G -h`)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Examples:")
	fmt.Fprintln(w, "  routerctl -B -f examples/ax23v/device.yaml")
	fmt.Fprintln(w, "  routerctl -Vf examples/ax23v/device.yaml")
	fmt.Fprintln(w, "  routerctl -Vc -r . -p policy-source HEAD")
	fmt.Fprintln(w, "  routerctl -Gcn")
	fmt.Fprintln(w, "  routerctl -Rx -i label.jpg -l layout.yaml -o /tmp/out")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Legacy subcommands (verify, verify commit, plan, git, regulatory, ...) remain supported.")
}

func (r *Registry) WriteOperationUsage(w io.Writer, op *Operation) {
	fmt.Fprintf(w, "Usage:\n  %s\n\n", op.UsageLine)
	fmt.Fprintf(w, "%s\n", op.Summary)

	if op.DefaultSubMode != nil || len(op.SubModes) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Modes:")
		if op.DefaultSubMode != nil {
			fmt.Fprintf(w, "  (default)          %s\n", op.DefaultSubMode.Summary)
		}
		for _, sm := range op.SubModes {
			fmt.Fprintf(w, "  -%c, --%-14s %s\n", sm.Short, sm.Long, sm.Summary)
		}
		fmt.Fprintf(w, "\nRun `routerctl -%c -<mode> -h` to see mode-specific options.\n", op.Short)
		if op.DefaultSubMode != nil && op.DefaultSubMode.NewFlags != nil {
			fs, _ := op.DefaultSubMode.NewFlags()
			fs.SortFlags = false
			if usages := fs.FlagUsages(); usages != "" {
				fmt.Fprintln(w, "\nDefault mode options:")
				fmt.Fprint(w, usages)
			}
		}
		return
	}

	if op.NewFlags != nil {
		fs, _ := op.NewFlags()
		fs.SortFlags = false
		if usages := fs.FlagUsages(); usages != "" {
			fmt.Fprintln(w, "\nOptions:")
			fmt.Fprint(w, usages)
		}
	}
}

func (r *Registry) WriteSubModeUsage(w io.Writer, op *Operation, sm *SubMode) {
	fmt.Fprintf(w, "Usage:\n  %s\n\n", sm.UsageLine)
	fmt.Fprintf(w, "%s\n", sm.Summary)
	if sm.NewFlags != nil {
		fs, _ := sm.NewFlags()
		fs.SortFlags = false
		if usages := fs.FlagUsages(); usages != "" {
			fmt.Fprintln(w, "\nOptions:")
			fmt.Fprint(w, usages)
		}
	}
}

func (r *Registry) flagNamesFor(fs *pflag.FlagSet) []string {
	var names []string
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		names = append(names, "--"+f.Name)
		if f.Shorthand != "" {
			names = append(names, "-"+f.Shorthand)
		}
	})
	sort.Strings(names)
	return names
}

func usage(w io.Writer) {
	defaultRegistry().WriteRootUsage(w)
}
