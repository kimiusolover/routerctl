package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"golang.org/x/term"
)

// runInteractive is a REPL: commands may be entered repeatedly, as in parted.
// Commands with omitted required parameters ask only for those parameters.
func runInteractive(in io.Reader, out io.Writer, info BuildInfo) error {
	if input, ok := in.(*os.File); ok && term.IsTerminal(int(input.Fd())) {
		return runInteractiveTerminal(input, out, info)
	}
	reader := bufio.NewReader(in)
	fmt.Fprintln(out, "routerctl interactive mode")
	fmt.Fprintln(out, "Enter `help` for commands, or `quit` to exit.")
	for {
		fmt.Fprint(out, "[routerctl]# ")
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" && errors.Is(err, io.EOF) {
			return nil
		}
		if line == "" {
			continue
		}
		quit, commandErr := executeInteractiveLine(reader, out, line, info)
		if commandErr != nil {
			return commandErr
		}
		if quit {
			return nil
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

func executeInteractiveLine(reader *bufio.Reader, out io.Writer, line string, info BuildInfo) (bool, error) {
	args, err := splitCommandLine(line)
	if err != nil {
		fmt.Fprintf(out, "routerctl: %v\n", err)
		return false, nil
	}
	switch args[0] {
	case "quit", "exit":
		return true, nil
	case "help", "?", "-h", "--help":
		interactiveUsage(out)
		return false, nil
	}

	reg := defaultRegistry()
	args, err = fillInteractiveArgs(reader, out, reg, args)
	if err != nil {
		fmt.Fprintf(out, "routerctl: %v\n", err)
		return false, nil
	}

	prep, err := reg.Prepare(args)
	if err != nil {
		fmt.Fprintf(out, "routerctl: %v\n", err)
		return false, nil
	}
	if prep.NeedsConfirm() {
		answer, confirmErr := promptDefault(reader, out, "Proceed with Git changes? [y/N]", "n")
		if confirmErr != nil {
			return false, confirmErr
		}
		if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			return false, nil
		}
	}

	ctx := &Context{
		Stdin:  reader,
		Stdout: out,
		Stderr: out,
		Info:   info,
	}
	if commandErr := reg.RunPrepared(ctx, prep); commandErr != nil {
		fmt.Fprintf(out, "routerctl: %v\n", commandErr)
	}
	return false, nil
}

func runInteractiveTerminal(in *os.File, out io.Writer, info BuildInfo) error {
	reader := bufio.NewReader(in)
	history := []string{}
	fmt.Fprintln(out, "routerctl interactive mode")
	fmt.Fprintln(out, "Enter `help` for commands, Tab to complete, or `quit` / Ctrl+D to exit.")
	for {
		state, err := term.MakeRaw(int(in.Fd()))
		if err != nil {
			return err
		}
		line, readErr := readInteractiveLine(reader, out, history)
		if restoreErr := term.Restore(int(in.Fd()), state); restoreErr != nil {
			return restoreErr
		}
		fmt.Fprintln(out)
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
		if strings.TrimSpace(line) != "" {
			history = append(history, line)
		}
		quit, err := executeInteractiveLine(reader, out, line, info)
		if err != nil {
			return err
		}
		if quit {
			return nil
		}
	}
}

func readInteractiveLine(reader *bufio.Reader, out io.Writer, history []string) (string, error) {
	buffer := []rune{}
	cursor := 0
	historyIndex := len(history)
	fmt.Fprint(out, "[routerctl]# ")
	for {
		r, _, err := reader.ReadRune()
		if err != nil {
			return "", err
		}
		switch r {
		case '\r', '\n':
			return string(buffer), nil
		case 3:
			return "", errors.New("interrupted")
		case 4:
			if len(buffer) == 0 {
				return "", io.EOF
			}
		case 8, 127:
			if cursor > 0 {
				buffer = append(buffer[:cursor-1], buffer[cursor:]...)
				cursor--
				redrawInteractiveLine(out, buffer, cursor)
			}
		case '\t':
			buffer = completeInteractiveLine(out, buffer)
			cursor = len(buffer)
		case 27:
			sequence, sequenceErr := readEscapeSequence(reader)
			if sequenceErr != nil {
				return "", sequenceErr
			}
			switch sequence {
			case 'A': // Up: most recent command, then older history.
				if historyIndex > 0 {
					historyIndex--
					buffer = []rune(history[historyIndex])
					cursor = len(buffer)
					redrawInteractiveLine(out, buffer, cursor)
				}
			case 'B': // Down deliberately clears the line, matching the requested UX.
				historyIndex = len(history)
				buffer = nil
				cursor = 0
				redrawInteractiveLine(out, buffer, cursor)
			case 'C':
				if cursor < len(buffer) {
					cursor++
					fmt.Fprint(out, "\033[C")
				}
			case 'D':
				if cursor > 0 {
					cursor--
					fmt.Fprint(out, "\033[D")
				}
			}
		default:
			if r >= 32 {
				buffer = append(buffer[:cursor], append([]rune{r}, buffer[cursor:]...)...)
				cursor++
				redrawInteractiveLine(out, buffer, cursor)
			}
		}
	}
}

func readEscapeSequence(reader *bufio.Reader) (rune, error) {
	first, _, err := reader.ReadRune()
	if err != nil {
		return 0, err
	}
	if first != '[' {
		return 0, nil
	}
	last, _, err := reader.ReadRune()
	return last, err
}

func redrawInteractiveLine(out io.Writer, buffer []rune, cursor int) {
	const prompt = "[routerctl]# "
	fmt.Fprintf(out, "\r\033[2K%s%s", prompt, string(buffer))
	if remaining := len(buffer) - cursor; remaining > 0 {
		fmt.Fprintf(out, "\033[%dD", remaining)
	}
}

func completeInteractiveLine(out io.Writer, buffer []rune) []rune {
	line := string(buffer)
	prefix := line[strings.LastIndexAny(line, " \t")+1:]
	candidates := completionCandidates(strings.Fields(line), strings.HasSuffix(line, " "))
	matches := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, prefix) {
			matches = append(matches, candidate)
		}
	}
	if len(matches) == 0 {
		fmt.Fprint(out, "\a")
		return buffer
	}
	if len(matches) == 1 {
		line = line[:len(line)-len(prefix)] + matches[0] + " "
		fmt.Fprint(out, matches[0][len(prefix):]+" ")
		return []rune(line)
	}
	common := longestCommonPrefix(matches)
	if common != prefix {
		line = line[:len(line)-len(prefix)] + common
		fmt.Fprint(out, common[len(prefix):])
		return []rune(line)
	}
	fmt.Fprintf(out, "\r\n%s\r\n[routerctl]# %s", strings.Join(matches, "  "), line)
	return buffer
}

func completionCandidates(words []string, trailingSpace bool) []string {
	reg := defaultRegistry()
	if len(words) == 0 || (len(words) == 1 && !trailingSpace) {
		var items []string
		for _, op := range reg.ops {
			items = append(items, "-"+string(op.Short), "--"+op.Long)
		}
		items = append(items, "-h", "-v", "build", "git", "help", "inspect", "plan", "quit", "regulatory", "resolve", "target", "verify", "verify-release", "version", "workspace")
		sort.Strings(items)
		return items
	}

	// Rule B operation completion (tokens starting with '-')
	if strings.HasPrefix(words[0], "-") {
		return ruleBCompletionCandidates(reg, words, trailingSpace)
	}

	// Legacy subcommand completion (preserved for existing workflows & tests)
	if len(words) == 1 && trailingSpace && isManifestCommand(words[0]) {
		return manifestPathsFromCWD()
	}
	if words[0] == "git" && len(words) <= 2 {
		return []string{"commit", "status", "sync"}
	}
	if words[0] == "target" && len(words) <= 2 {
		return []string{"list"}
	}
	if words[0] == "workspace" && len(words) <= 2 {
		return []string{"doctor"}
	}
	if words[0] != "regulatory" {
		return nil
	}
	if len(words) == 1 || (len(words) == 2 && !trailingSpace) {
		return []string{"bundle", "derive", "explain", "import", "label", "profile", "validate"}
	}
	switch words[1] {
	case "import":
		return []string{"mic"}
	case "profile":
		return []string{"check"}
	case "label":
		return []string{"extract", "verify"}
	case "bundle":
		return []string{"create"}
	}
	return nil
}

func ruleBCompletionCandidates(reg *Registry, words []string, trailingSpace bool) []string {
	scanWords := words
	if !trailingSpace && len(words) > 1 {
		scanWords = words[:len(words)-1]
	}

	op, rest, err := reg.extractOperation(scanWords)
	if err != nil || op == nil {
		return nil
	}

	// If the preceding word is -f / --file on a manifest operation, suggest manifest paths.
	if trailingSpace && len(words) > 0 && (words[len(words)-1] == "-f" || words[len(words)-1] == "--file") {
		if op.Complete == CompleteManifest || (op.DefaultSubMode != nil && op.DefaultSubMode.Complete == CompleteManifest) {
			return manifestPathsFromCWD()
		}
	}

	if len(op.SubModes) > 0 {
		sub, _, subErr := extractSubMode(op, rest)
		if subErr != nil {
			return nil
		}
		if sub == nil {
			var candidates []string
			for _, sm := range op.SubModes {
				candidates = append(candidates, "-"+string(sm.Short), "--"+sm.Long)
			}
			if op.DefaultSubMode != nil && op.DefaultSubMode.NewFlags != nil {
				fs, _ := op.DefaultSubMode.NewFlags()
				candidates = append(candidates, reg.flagNamesFor(fs)...)
				if op.DefaultSubMode.Complete == CompleteManifest {
					candidates = append(candidates, manifestPathsFromCWD()...)
				}
			}
			sort.Strings(candidates)
			return candidates
		}
		fs, _ := sub.NewFlags()
		candidates := reg.flagNamesFor(fs)
		if sub.Complete == CompleteManifest {
			candidates = append(candidates, manifestPathsFromCWD()...)
		}
		return candidates
	}

	var candidates []string
	if op.NewFlags != nil {
		fs, _ := op.NewFlags()
		candidates = append(candidates, reg.flagNamesFor(fs)...)
	}
	if op.Complete == CompleteManifest {
		candidates = append(candidates, manifestPathsFromCWD()...)
	}
	return candidates
}

func manifestPathsFromCWD() []string {
	root, err := os.Getwd()
	if err != nil {
		return nil
	}
	candidates := findDeviceManifests(root)
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		paths = append(paths, candidate.Path)
	}
	return paths
}

func isManifestCommand(command string) bool {
	return command == "build" || command == "inspect" || command == "plan" || command == "resolve" || command == "verify"
}

func longestCommonPrefix(values []string) string {
	if len(values) == 0 {
		return ""
	}
	prefix := values[0]
	for _, value := range values[1:] {
		for !strings.HasPrefix(value, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	return prefix
}

func interactiveUsage(out io.Writer) {
	fprintln := func(s string) { fmt.Fprintln(out, s) }
	fprintln("Commands are the same as the normal CLI (Rule B uppercase operations + legacy subcommands). Examples:")
	fprintln("  -I -f [manifest]           -P -f [manifest]          -V -f [manifest]")
	fprintln("  -S -f [manifest]           -B -f [manifest]          -T (targets)   -W (workspace)")
	fprintln("  -Vc [-r PATH] [-p PROFILE] [revision]")
	fprintln("  -Vl -m [manifest.json] -s [SHA256SUMS] -p [provenance.json]")
	fprintln("  -G -s|-c|-y [-r PATH] [-m TEXT] [-n]")
	fprintln("  -R -m|-v|-d|-e|-p|-b|-x|-k [options]   (try `-R -h` for all regulatory modes)")
	fprintln("  -v (version)               help                      quit")
}

func fillInteractiveArgs(reader *bufio.Reader, out io.Writer, reg *Registry, args []string) ([]string, error) {
	if len(args) == 0 {
		return args, nil
	}

	// Legacy `git` with no subcommand
	if (args[0] == "git" || args[0] == "repo") && len(args) == 1 {
		value, err := promptRequired(reader, out, "Git mode (status, commit, sync)")
		if err != nil {
			return nil, err
		}
		return append(args, value), nil
	}

	// Rule B `-G` with no submode
	if (args[0] == "-G" || args[0] == "--git") && len(args) == 1 {
		value, err := promptRequired(reader, out, "Git mode (-s status, -c commit, -y sync)")
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(value, "-") {
			value = "--" + value
		}
		return append(args, value), nil
	}

	prep, err := reg.Prepare(args)
	if err != nil || prep.helpOnly || prep.global != "" {
		return args, nil
	}

	var prompts []PromptSpec
	if prep.sub != nil {
		prompts = prep.sub.Prompts
	} else if prep.op != nil {
		prompts = prep.op.Prompts
	}
	if len(prompts) == 0 {
		return args, nil
	}

	// If positional arguments were already provided (e.g. `verify device.yaml` or
	// `regulatory explain derived.json key`), do not prompt for flag equivalents.
	if len(prep.posArgs) > 0 {
		return args, nil
	}

	// Check whether any required prompt flag is missing; skip prompting if satisfied.
	missingRequired := false
	for _, spec := range prompts {
		if !spec.Required {
			continue
		}
		if !isPromptFlagSet(prep, spec.Flag) {
			missingRequired = true
			break
		}
	}
	if !missingRequired {
		return args, nil
	}

	// Special case: `regulatory import mic --bundle <path>` does not need -f.
	if prep.op != nil && prep.op.ID == "regulatory" && prep.sub != nil && prep.sub.ID == "import" && isPromptFlagSet(prep, "--bundle") {
		return args, nil
	}

	updated := append([]string{}, args...)
	for _, spec := range prompts {
		if isPromptFlagSet(prep, spec.Flag) {
			continue
		}
		var value string
		if spec.Required {
			value, err = promptRequired(reader, out, spec.Label)
		} else {
			value, err = promptDefault(reader, out, spec.Label, "")
		}
		if err != nil {
			return nil, err
		}
		if value != "" {
			if spec.Flag != "" {
				updated = append(updated, spec.Flag, value)
			} else {
				updated = append(updated, value)
			}
		}
	}
	return updated, nil
}

func isPromptFlagSet(prep *preparedCommand, flagToken string) bool {
	if prep.fs == nil || flagToken == "" {
		return false
	}
	if strings.HasPrefix(flagToken, "--") {
		f := prep.fs.Lookup(strings.TrimPrefix(flagToken, "--"))
		return f != nil && strings.TrimSpace(f.Value.String()) != ""
	}
	if strings.HasPrefix(flagToken, "-") && len(flagToken) == 2 {
		f := prep.fs.ShorthandLookup(flagToken[1:2])
		return f != nil && strings.TrimSpace(f.Value.String()) != ""
	}
	return false
}

func splitCommandLine(line string) ([]string, error) {
	var args []string
	var current strings.Builder
	var quote rune
	escaped := false
	for _, r := range line {
		if escaped {
			current.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' {
			if current.Len() > 0 {
				args = append(args, current.String())
				current.Reset()
			}
			continue
		}
		current.WriteRune(r)
	}
	if escaped {
		return nil, errors.New("unfinished escape")
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if current.Len() > 0 {
		args = append(args, current.String())
	}
	if len(args) == 0 {
		return nil, errors.New("empty command")
	}
	return args, nil
}

func promptRequired(reader *bufio.Reader, out io.Writer, label string) (string, error) {
	value, err := promptDefault(reader, out, label, "")
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", fmt.Errorf("%s is required", strings.ToLower(label))
	}
	return value, nil
}

func promptDefault(reader *bufio.Reader, out io.Writer, label, fallback string) (string, error) {
	if fallback == "" {
		fmt.Fprintf(out, "%s: ", label)
	} else {
		fmt.Fprintf(out, "%s [%s]: ", label, fallback)
	}
	value, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	value = strings.TrimSpace(value)
	if value == "" && errors.Is(err, io.EOF) {
		return "", io.EOF
	}
	if value == "" {
		return fallback, nil
	}
	return value, nil
}
