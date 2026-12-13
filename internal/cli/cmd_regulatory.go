package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/example/routerctl/internal/regulatory"
	"github.com/example/routerctl/internal/regulatory/derive"
	"github.com/example/routerctl/internal/regulatory/explain"
	"github.com/example/routerctl/internal/regulatory/importer/mic"
	"github.com/example/routerctl/internal/regulatory/label"
	"github.com/example/routerctl/internal/regulatory/profile"
	"github.com/example/routerctl/internal/regulatory/validate"
	"github.com/spf13/pflag"
)

type cropList []label.CropTarget

func (c *cropList) String() string {
	var parts []string
	for _, target := range *c {
		parts = append(parts, fmt.Sprintf("%s=%s", target.Role, target.Geometry))
	}
	return strings.Join(parts, ", ")
}

func (c *cropList) Set(value string) error {
	parts := strings.SplitN(value, "=", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid crop format %q (must be role=WxH+X+Y)", value)
	}
	*c = append(*c, label.CropTarget{
		Role:     strings.TrimSpace(parts[0]),
		Geometry: strings.TrimSpace(parts[1]),
	})
	return nil
}

func (c *cropList) Type() string {
	return "role=WxH+X+Y"
}

type regImportOptions struct {
	Authority string
	File      string
	Bundle    string
	Format    string
}

type regSingleFileOptions struct {
	File   string
	Format string
}

type regExplainOptions struct {
	File string
	Key  string
}

type regBundleCreateOptions struct {
	Authority      string
	Number         string
	SourceURL      string
	CheckedAt      string
	CheckedBy      string
	NumberEvidence string
	Report         string
	Vendor         string
	Model          string
	Revision       string
	Format         string
}

type regLabelExtractOptions struct {
	ImagePath   string
	OutDir      string
	LayoutID    string
	LayoutPath  string
	SrcSHA256   string
	Vendor      string
	Model       string
	Revision    string
	CertNumber  string
	Status      string
	MinConf     float64
	OCRPattern  string
	OCRLang     string
	OCROptional bool
	RunOCR      bool
	NoOCR       bool
	Crops       cropList
	Format      string
	fs          *pflag.FlagSet
}

func regulatoryOperation() *Operation {
	importMode := &SubMode{
		ID:        "import",
		Short:     'm',
		Long:      "import",
		Summary:   "Import a local regulatory test report or evidence bundle",
		UsageLine: "routerctl -Rm [-a mic] (-f <document> | --bundle <bundle.json>)",
		Prompts: []PromptSpec{
			{Label: "MIC document path (or pass --bundle PATH)", Flag: "-f", Required: true},
		},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regImportOptions{}
			fs := pflag.NewFlagSet("routerctl -Rm", pflag.ContinueOnError)
			fs.StringVarP(&opts.Authority, "authority", "a", "mic", "Regulatory authority adapter (mic)")
			fs.StringVarP(&opts.File, "file", "f", "", "Local certification document (.pdf or .txt)")
			fs.StringVar(&opts.Bundle, "bundle", "", "Reviewed regulatory evidence bundle (.json or .yaml)")
			fs.StringVarP(&opts.Format, "format", "o", "", "Output format (json or yaml)")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*regImportOptions)
			format, err := parseOutputFormat(opts.Format)
			if err != nil {
				return err
			}
			authority := strings.ToLower(strings.TrimSpace(opts.Authority))
			if authority != "mic" {
				return fmt.Errorf("regulatory import: unsupported authority %q (supported: mic)", opts.Authority)
			}
			if opts.Bundle != "" {
				if opts.File != "" || len(posArgs) > 0 {
					return errors.New("regulatory import: --bundle cannot be combined with -f/--file or positional document")
				}
				return runMICImportBundle(ctx, opts.Bundle, format)
			}
			docPath, err := resolveSingleFile(opts.File, posArgs, "MIC document")
			if err != nil {
				return err
			}
			doc, err := regulatory.ReadDocument(docPath)
			if err != nil {
				return err
			}
			adapter := mic.Importer{}
			if !adapter.Detect(doc) {
				return errors.New("mic: document does not look like an MIC certification document")
			}
			record, err := adapter.Extract(doc)
			if err != nil {
				return err
			}
			return printStructured(ctx.Stdout, record, format, FormatJSON)
		},
	}

	validateMode := &SubMode{
		ID:        "validate",
		Short:     'v',
		Long:      "validate",
		Summary:   "Validate an imported certification record JSON",
		UsageLine: "routerctl -Rv -f <record.json>",
		Prompts:   []PromptSpec{{Label: "Certification record path", Flag: "-f", Required: true}},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regSingleFileOptions{}
			fs := pflag.NewFlagSet("routerctl -Rv", pflag.ContinueOnError)
			fs.StringVarP(&opts.File, "file", "f", "", "Certification record JSON path")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*regSingleFileOptions)
			path, err := resolveSingleFile(opts.File, posArgs, "certification record")
			if err != nil {
				return err
			}
			record, err := regulatory.ReadRecord(path)
			if err != nil {
				return err
			}
			if err := validate.Record(record); err != nil {
				return err
			}
			fmt.Fprintln(ctx.Stdout, "OK")
			return nil
		},
	}

	deriveMode := &SubMode{
		ID:        "derive",
		Short:     'd',
		Long:      "derive",
		Summary:   "Derive minimal constraints from certified_max observations",
		UsageLine: "routerctl -Rd -f <record.json> [-o json|yaml]",
		Prompts:   []PromptSpec{{Label: "Certification record path", Flag: "-f", Required: true}},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regSingleFileOptions{}
			fs := pflag.NewFlagSet("routerctl -Rd", pflag.ContinueOnError)
			fs.StringVarP(&opts.File, "file", "f", "", "Certification record JSON path")
			fs.StringVarP(&opts.Format, "format", "o", "", "Output format (json or yaml)")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*regSingleFileOptions)
			format, err := parseOutputFormat(opts.Format)
			if err != nil {
				return err
			}
			path, err := resolveSingleFile(opts.File, posArgs, "certification record")
			if err != nil {
				return err
			}
			record, err := regulatory.ReadRecord(path)
			if err != nil {
				return err
			}
			derived, err := derive.Constraints(record)
			if err != nil {
				return err
			}
			return printStructured(ctx.Stdout, derived, format, FormatJSON)
		},
	}

	explainMode := &SubMode{
		ID:        "explain",
		Short:     'e',
		Long:      "explain",
		Summary:   "Explain provenance for a derived constraint key",
		UsageLine: "routerctl -Re -f <derived.json> --key <key>",
		Prompts: []PromptSpec{
			{Label: "Derived constraints path", Flag: "-f", Required: true},
			{Label: "Constraint key", Flag: "--key", Required: true},
		},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regExplainOptions{}
			fs := pflag.NewFlagSet("routerctl -Re", pflag.ContinueOnError)
			fs.StringVarP(&opts.File, "file", "f", "", "Derived constraints JSON path")
			fs.StringVar(&opts.Key, "key", "", "Constraint key to explain (e.g. wifi.5GHz.max_tx_power_dbm)")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*regExplainOptions)
			derivedPath, key, err := resolveExplainInputs(opts, posArgs)
			if err != nil {
				return err
			}
			derived, err := regulatory.ReadDerived(derivedPath)
			if err != nil {
				return err
			}
			text, err := explain.Constraint(derived, key)
			if err != nil {
				return err
			}
			fmt.Fprint(ctx.Stdout, text)
			return nil
		},
	}

	profileCheckMode := &SubMode{
		ID:        "profile-check",
		Short:     'p',
		Long:      "profile-check",
		Summary:   "Validate a fail-closed CertificationProfile YAML",
		UsageLine: "routerctl -Rp -f <certification-profile.yaml>",
		Prompts:   []PromptSpec{{Label: "Certification profile path", Flag: "-f", Required: true}},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regSingleFileOptions{}
			fs := pflag.NewFlagSet("routerctl -Rp", pflag.ContinueOnError)
			fs.StringVarP(&opts.File, "file", "f", "", "Certification profile YAML path")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*regSingleFileOptions)
			path, err := resolveSingleFile(opts.File, posArgs, "certification profile")
			if err != nil {
				return err
			}
			p, err := profile.Read(path)
			if err != nil {
				return err
			}
			if err := profile.Validate(p); err != nil {
				return err
			}
			if !p.TXPermitted() {
				fmt.Fprintln(ctx.Stdout, "VALID: TX DENIED (evidence is not verified)")
				return nil
			}
			fmt.Fprintln(ctx.Stdout, "VALID: TX may be evaluated against runtime hardware/driver constraints")
			return nil
		},
	}

	bundleCreateMode := &SubMode{
		ID:        "bundle-create",
		Short:     'b',
		Long:      "bundle-create",
		Summary:   "Create a SHA-256 verified regulatory evidence bundle",
		UsageLine: "routerctl -Rb --authority MIC --number <no> --source-url <url> --checked-at <RFC3339> --checked-by <reviewer> --number-evidence <file> --report <file> --vendor <v> --model <m> --revision <r>",
		Prompts: []PromptSpec{
			{Label: "Authority", Flag: "--authority", Required: true},
			{Label: "Certification number", Flag: "--number", Required: true},
			{Label: "Exact source URL", Flag: "--source-url", Required: true},
			{Label: "Checked at (RFC3339)", Flag: "--checked-at", Required: true},
			{Label: "Checked by", Flag: "--checked-by", Required: true},
			{Label: "Number evidence file", Flag: "--number-evidence", Required: true},
			{Label: "Test report file", Flag: "--report", Required: true},
			{Label: "Vendor", Flag: "--vendor", Required: true},
			{Label: "Model", Flag: "--model", Required: true},
			{Label: "Revision", Flag: "--revision", Required: true},
		},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regBundleCreateOptions{}
			fs := pflag.NewFlagSet("routerctl -Rb", pflag.ContinueOnError)
			fs.StringVar(&opts.Authority, "authority", "", "Regulatory authority (e.g. MIC)")
			fs.StringVar(&opts.Number, "number", "", "Certification number")
			fs.StringVar(&opts.SourceURL, "source-url", "", "Exact official source URL")
			fs.StringVar(&opts.CheckedAt, "checked-at", "", "Verification timestamp (RFC3339)")
			fs.StringVar(&opts.CheckedBy, "checked-by", "", "Human reviewer name")
			fs.StringVar(&opts.NumberEvidence, "number-evidence", "", "Local certification number evidence file")
			fs.StringVar(&opts.Report, "report", "", "Local test report document file")
			fs.StringVar(&opts.Vendor, "vendor", "", "Device vendor")
			fs.StringVar(&opts.Model, "model", "", "Device model")
			fs.StringVar(&opts.Revision, "revision", "", "Hardware revision")
			fs.StringVarP(&opts.Format, "format", "o", "", "Output format (json or yaml)")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			if len(posArgs) > 0 {
				return errors.New("bundle create: unexpected positional arguments")
			}
			opts := raw.(*regBundleCreateOptions)
			format, err := parseOutputFormat(opts.Format)
			if err != nil {
				return err
			}
			required := []struct{ name, val string }{
				{"--authority", opts.Authority},
				{"--number", opts.Number},
				{"--source-url", opts.SourceURL},
				{"--checked-at", opts.CheckedAt},
				{"--checked-by", opts.CheckedBy},
				{"--number-evidence", opts.NumberEvidence},
				{"--report", opts.Report},
				{"--vendor", opts.Vendor},
				{"--model", opts.Model},
				{"--revision", opts.Revision},
			}
			var missing []string
			for _, item := range required {
				if strings.TrimSpace(item.val) == "" {
					missing = append(missing, item.name)
				}
			}
			if len(missing) > 0 {
				return fmt.Errorf("bundle create: missing required option(s): %s", strings.Join(missing, ", "))
			}
			bundle, err := regulatory.CreateBundle(
				opts.Authority, opts.Number, opts.SourceURL,
				opts.CheckedAt, opts.CheckedBy, opts.NumberEvidence,
				opts.Report, opts.Vendor, opts.Model, opts.Revision,
			)
			if err != nil {
				return err
			}
			return printStructured(ctx.Stdout, bundle, format, FormatJSON)
		},
	}

	labelExtractMode := &SubMode{
		ID:        "label-extract",
		Short:     'x',
		Long:      "label-extract",
		Summary:   "Extract reviewed label evidence crops from a label photograph",
		UsageLine: "routerctl -Rx -i <image> -l <layout.yaml> -o <out-dir> [options]",
		Prompts: []PromptSpec{
			{Label: "Source label image path", Flag: "-i", Required: true},
			{Label: "Reviewed label layout path", Flag: "-l", Required: true},
			{Label: "Output bundle directory", Flag: "-o", Required: true},
			{Label: "Vendor (optional)", Flag: "--vendor", Required: false},
			{Label: "Model (optional)", Flag: "--model", Required: false},
			{Label: "Hardware revision (optional)", Flag: "--revision", Required: false},
			{Label: "Certification number (optional)", Flag: "--cert-number", Required: false},
			{Label: "Review status (optional)", Flag: "--status", Required: false},
		},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regLabelExtractOptions{}
			fs := pflag.NewFlagSet("routerctl -Rx", pflag.ContinueOnError)
			opts.fs = fs
			fs.SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
				if name == "output" {
					return pflag.NormalizedName("out")
				}
				return pflag.NormalizedName(name)
			})
			fs.StringVarP(&opts.ImagePath, "image", "i", "", "Path to source label image")
			fs.StringVarP(&opts.LayoutPath, "layout", "l", "", "Reviewed YAML label-layout definition")
			fs.StringVarP(&opts.OutDir, "out", "o", "", "Output bundle directory (alias: --output)")
			fs.StringVar(&opts.LayoutID, "layout-id", "", "Layout identifier (when using --crop directly)")
			fs.StringVar(&opts.SrcSHA256, "source-sha256", "", "Expected SHA-256 hash of source image")
			fs.StringVar(&opts.Vendor, "vendor", "", "Vendor name")
			fs.StringVar(&opts.Model, "model", "", "Model name")
			fs.StringVar(&opts.Revision, "revision", "", "Hardware revision")
			fs.StringVar(&opts.CertNumber, "cert-number", "", "Reviewed certification number")
			fs.StringVar(&opts.Status, "status", "", "Review status")
			fs.BoolVar(&opts.RunOCR, "ocr", false, "Enable OCR candidate extraction (disabled by default)")
			fs.BoolVar(&opts.NoOCR, "no-ocr", true, "Disable OCR candidate extraction (legacy alias; disabled by default)")
			_ = fs.MarkHidden("no-ocr")
			fs.Float64Var(&opts.MinConf, "min-conf", 60.0, "Minimum confidence score for OCR")
			fs.StringVar(&opts.OCRPattern, "ocr-pattern", `\d{3}-\d{6}`, "Regex pattern for certification numbers")
			fs.StringVar(&opts.OCRLang, "ocr-lang", "eng", "OCR language")
			fs.BoolVar(&opts.OCROptional, "ocr-optional", false, "Do not fail if OCR candidate extraction fails")
			fs.Var(&opts.Crops, "crop", "Crop specification in format role=WxH+X+Y")
			fs.StringVar(&opts.Format, "format", "", "Output format (yaml or json)")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			if len(posArgs) > 0 {
				return errors.New("label extract: unexpected positional arguments")
			}
			return runRegulatoryLabelExtractOpts(ctx, raw.(*regLabelExtractOptions))
		},
	}

	labelVerifyMode := &SubMode{
		ID:        "label-verify",
		Short:     'k',
		Long:      "label-verify",
		Summary:   "Verify integrity of an extracted label evidence bundle directory",
		UsageLine: "routerctl -Rk -f <bundle-dir>",
		Prompts:   []PromptSpec{{Label: "Label evidence bundle directory", Flag: "-f", Required: true}},
		NewFlags: func() (*pflag.FlagSet, any) {
			opts := &regSingleFileOptions{}
			fs := pflag.NewFlagSet("routerctl -Rk", pflag.ContinueOnError)
			fs.StringVarP(&opts.File, "file", "f", "", "Label evidence bundle directory")
			return fs, opts
		},
		Run: func(ctx *Context, raw any, posArgs []string) error {
			opts := raw.(*regSingleFileOptions)
			dir, err := resolveSingleFile(opts.File, posArgs, "label evidence bundle directory")
			if err != nil {
				return err
			}
			if _, err := label.VerifyBundleDirectory(dir); err != nil {
				return err
			}
			fmt.Fprintln(ctx.Stdout, "OK")
			return nil
		},
	}

	return &Operation{
		ID:        "regulatory",
		Short:     'R',
		Long:      "regulatory",
		Summary:   "Regulatory evidence workflow (-m/-v/-d/-e/-p/-b/-x/-k)",
		UsageLine: "routerctl -R -m|-v|-d|-e|-p|-b|-x|-k [options]",
		SubModes: []*SubMode{
			importMode,
			validateMode,
			deriveMode,
			explainMode,
			profileCheckMode,
			bundleCreateMode,
			labelExtractMode,
			labelVerifyMode,
		},
	}
}

func runMICImportBundle(ctx *Context, bundlePath string, format OutputFormat) error {
	bundle, err := regulatory.ReadBundle(bundlePath)
	if err != nil {
		return err
	}
	if bundle.Authority != "MIC" || bundle.Jurisdiction != "JP" {
		return errors.New("mic: bundle must be for JP/MIC")
	}
	for _, entry := range bundle.Documents {
		if entry.Role != "test_report" {
			continue
		}
		doc, err := regulatory.ReadDocument(filepath.Join(filepath.Dir(bundlePath), entry.File))
		if err != nil {
			return err
		}
		record, err := (mic.Importer{}).ExtractWithNumber(doc, bundle.CertificationNumber, bundle.NumberSource)
		if err != nil {
			return err
		}
		if err := mic.MatchesDevice(record, bundle.Device); err != nil {
			return err
		}
		return printStructured(ctx.Stdout, record, format, FormatJSON)
	}
	return errors.New("mic: bundle has no test_report document")
}

func resolveExplainInputs(opts *regExplainOptions, posArgs []string) (string, string, error) {
	if opts.File != "" && opts.Key != "" {
		if len(posArgs) > 0 {
			return "", "", errors.New("regulatory explain: unexpected positional arguments with -f and --key")
		}
		return opts.File, opts.Key, nil
	}
	if opts.File == "" && opts.Key == "" && len(posArgs) == 2 {
		return posArgs[0], posArgs[1], nil
	}
	if opts.File != "" && opts.Key == "" && len(posArgs) == 1 {
		return opts.File, posArgs[0], nil
	}
	return "", "", errors.New("usage: routerctl -Re -f <derived.json> --key <key>")
}

func runRegulatoryLabelExtractOpts(ctx *Context, opts *regLabelExtractOptions) error {
	format, err := parseOutputFormat(opts.Format)
	if err != nil {
		return err
	}
	if opts.ImagePath == "" {
		return errors.New("label extract: -i/--image is required")
	}
	if opts.OutDir == "" {
		return errors.New("label extract: -o/--out is required")
	}
	if opts.fs != nil && opts.fs.Changed("ocr") && opts.fs.Changed("no-ocr") {
		return errors.New("label extract: --ocr and --no-ocr cannot be combined")
	}
	runOCR := opts.RunOCR
	if opts.fs != nil && opts.fs.Changed("no-ocr") {
		runOCR = !opts.NoOCR
	}

	layoutID := opts.LayoutID
	crops := opts.Crops
	if opts.LayoutPath != "" {
		if layoutID != "" || len(crops) != 0 {
			return errors.New("label extract: -l/--layout cannot be combined with --layout-id or --crop")
		}
		loaded, loadedCrops, err := label.LoadLayout(opts.LayoutPath)
		if err != nil {
			return err
		}
		layoutID, crops = loaded.Metadata.Name, cropList(loadedCrops)
	}
	if layoutID == "" || len(crops) == 0 {
		return errors.New("label extract: -l/--layout is required")
	}

	var pattern *regexp.Regexp
	if runOCR && opts.OCRPattern != "" {
		var err error
		pattern, err = regexp.Compile(opts.OCRPattern)
		if err != nil {
			return fmt.Errorf("invalid ocr-pattern regex: %w", err)
		}
	}

	bundle, err := label.ExtractAndCommitBundleWithOptions(context.Background(), label.ExtractOptions{
		SourcePath:   opts.ImagePath,
		SourceSHA256: opts.SrcSHA256,
		LayoutID:     layoutID,
		FinalDir:     opts.OutDir,
		Crops:        crops,
		RunOCR:       runOCR,
		OCROptional:  opts.OCROptional,
		OCRLang:      opts.OCRLang,
		OCRPattern:   pattern,
		MinConf:      opts.MinConf,
		Reviewed: label.ReviewedSpec{
			Vendor:              opts.Vendor,
			Model:               opts.Model,
			HardwareRevision:    opts.Revision,
			CertificationNumber: opts.CertNumber,
			Status:              opts.Status,
		},
	})
	if err != nil {
		return err
	}

	return printStructured(ctx.Stdout, bundle, format, FormatYAML)
}
