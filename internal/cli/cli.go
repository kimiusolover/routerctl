package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"
)

type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

type OutputFormat string

const (
	FormatDefault OutputFormat = ""
	FormatJSON    OutputFormat = "json"
	FormatYAML    OutputFormat = "yaml"
	FormatText    OutputFormat = "text"
)

// Context carries I/O streams and build metadata for a single CLI invocation.
type Context struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Info   BuildInfo
}

// Run executes routerctl using standard OS I/O streams.
func Run(args []string, info BuildInfo) error {
	return RunWithIO(args, info, os.Stdin, os.Stdout, os.Stderr)
}

// RunWithIO executes routerctl using the supplied I/O streams.
func RunWithIO(args []string, info BuildInfo, in io.Reader, out, errOut io.Writer) error {
	ctx := &Context{
		Stdin:  in,
		Stdout: out,
		Stderr: errOut,
		Info:   info,
	}
	reg := defaultRegistry()

	if len(args) == 0 {
		if f, ok := in.(*os.File); ok && isTerminal(f) {
			return runInteractive(in, out, info)
		}
		nextSteps(out)
		return nil
	}

	return reg.Execute(ctx, args)
}

func isTerminal(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printYAML(w io.Writer, v any) error {
	data, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(w, string(data))
	return err
}

func printStructured(w io.Writer, v any, requested, fallback OutputFormat) error {
	format := requested
	if format == FormatDefault {
		format = fallback
	}
	switch OutputFormat(strings.ToLower(string(format))) {
	case FormatJSON:
		return printJSON(w, v)
	case FormatYAML:
		return printYAML(w, v)
	default:
		return fmt.Errorf("unsupported format %q (expected json or yaml)", requested)
	}
}

func resolveSingleFile(flagVal string, posArgs []string, label string) (string, error) {
	flagVal = strings.TrimSpace(flagVal)
	if flagVal != "" && len(posArgs) > 0 {
		return "", fmt.Errorf("specify %s either with -f/--file or as a positional argument, not both", label)
	}
	if len(posArgs) > 1 {
		return "", fmt.Errorf("expected at most one %s argument, got %d", label, len(posArgs))
	}
	if flagVal != "" {
		return flagVal, nil
	}
	if len(posArgs) == 1 {
		return strings.TrimSpace(posArgs[0]), nil
	}
	return "", fmt.Errorf("%s is required (pass -f <path> or a positional path)", label)
}

func requireFlags(fs *pflag.FlagSet, names ...string) error {
	var missing []string
	for _, name := range names {
		f := fs.Lookup(name)
		if f == nil || strings.TrimSpace(f.Value.String()) == "" {
			missing = append(missing, "--"+name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required option(s): %s", strings.Join(missing, ", "))
	}
	return nil
}

func parseOutputFormat(raw string) (OutputFormat, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "":
		return FormatDefault, nil
	case "json":
		return FormatJSON, nil
	case "yaml", "yml":
		return FormatYAML, nil
	default:
		return "", errors.New("format must be json or yaml")
	}
}
