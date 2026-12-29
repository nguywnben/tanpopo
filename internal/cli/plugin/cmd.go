// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

// Package plugin implements the `tanpopo plugin` Extension SDK subcommand tree
// (init, validate, test, pack) over internal/extension/testharness (TP-IMP-0014).
package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/nguywnben/tanpopo/internal/extension/builtin"
	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/extension/tpkg"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// Options configures CLI output formatting shared with the root `tanpopo` command.
type Options struct {
	OutputFormat *string
	Stdout       io.Writer
	Stderr       io.Writer
	Locale       i18n.Locale
}

func resolveLocale(opts Options) i18n.Locale {
	if opts.Locale == "" {
		return i18n.LocaleEn
	}
	return opts.Locale
}

// NewCommand constructs the `tanpopo plugin` Cobra command tree.
func NewCommand(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	pluginCmd := &cobra.Command{
		Use:   "plugin",
		Short: i18n.T(loc, "cli.plugin.short"),
		Long:  i18n.T(loc, "cli.plugin.long"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}

	pluginCmd.AddCommand(
		newInitCmd(opts),
		newValidateCmd(opts),
		newTestCmd(opts),
		newPackCmd(opts),
		newVerifyCmd(opts),
		newMigrateCheckCmd(opts),
		newProfileCmd(opts),
		newDevCmd(opts),
		newReleaseSignCmd(opts),
		newReleaseVerifyCmd(opts),
	)
	return pluginCmd
}

func outputFormat(opts Options) string {
	if opts.OutputFormat == nil || strings.TrimSpace(*opts.OutputFormat) == "" {
		return "table"
	}
	return strings.ToLower(strings.TrimSpace(*opts.OutputFormat))
}

func validateOutputFormat(loc i18n.Locale, fmtName string) error {
	switch strings.ToLower(strings.TrimSpace(fmtName)) {
	case "", "table", "json", "yaml":
		return nil
	default:
		return &testharness.ExitError{
			Code:    testharness.ExitValidation,
			Message: i18n.T(loc, "cli.err.unsupported_output", "format", fmt.Sprintf("%q", fmtName)),
		}
	}
}

func newInitCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var (
		tier      string
		namespace string
		dir       string
		force     bool
		lang      string
		category  string
	)
	cmd := &cobra.Command{
		Use:   "init <name>",
		Short: i18n.T(loc, "cli.plugin.init.short"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(loc, outputFormat(opts)); err != nil {
				return err
			}
			res, err := testharness.ScaffoldExtension(testharness.ScaffoldOptions{
				Name:      args[0],
				Namespace: namespace,
				Tier:      tier,
				Dir:       dir,
				Force:     force,
				Lang:      lang,
				Category:  category,
			})
			if err != nil {
				return err
			}
			return renderScaffold(cmd, opts, res)
		},
	}
	cmd.Flags().StringVar(&tier, "tier", "1", i18n.T(loc, "cli.plugin.init.flag.tier"))
	cmd.Flags().StringVar(&namespace, "namespace", "example", i18n.T(loc, "cli.plugin.init.flag.namespace"))
	cmd.Flags().StringVarP(&dir, "dir", "o", "", i18n.T(loc, "cli.plugin.init.flag.dir"))
	cmd.Flags().BoolVar(&force, "force", false, i18n.T(loc, "cli.plugin.init.flag.force"))
	// CR C1: the flag is --sdk-lang, not the spec's --lang — the root
	// persistent --lang locale flag (cmd/tanpopo) owns that name on the
	// real binary (DEV-0086-E, recorded at acceptance).
	cmd.Flags().StringVar(&lang, "sdk-lang", "", "Authoring SDK language: go|rust|ts|ts-aot|yaml|sidecar-go (TP-IMP-0086)")
	cmd.Flags().StringVar(&category, "category", "", "12-category contract, e.g. PROVIDER_ADAPTER, TOOL_CONNECTOR (TP-IMP-0086)")
	return cmd
}

func newValidateCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	cmd := &cobra.Command{
		Use:   "validate [dir]",
		Short: i18n.T(loc, "cli.plugin.validate.short"),
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(loc, outputFormat(opts)); err != nil {
				return err
			}
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			report, _, _, err := testharness.ValidateExtensionDir(cmd.Context(), target)
			if err != nil {
				return err
			}
			return renderValidate(cmd, opts, report)
		},
	}
	return cmd
}

func newTestCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var cassettePath string
	var fuzzDuration string
	cmd := &cobra.Command{
		Use:   "test [dir]",
		Short: i18n.T(loc, "cli.plugin.test.short"),
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(loc, outputFormat(opts)); err != nil {
				return err
			}
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			// SEC-0086-L2: parse and cap --fuzz before running anything
			// (max 10m, mirroring the profiler iteration bound).
			var fuzzDur time.Duration
			if strings.TrimSpace(fuzzDuration) != "" {
				dur, perr := time.ParseDuration(strings.TrimSpace(fuzzDuration))
				if perr != nil || dur <= 0 || dur > 10*time.Minute {
					return &testharness.ExitError{Code: testharness.ExitValidation, Message: fmt.Sprintf("--fuzz %q must be a positive duration up to 10m, like 10s", fuzzDuration), Cause: perr}
				}
				fuzzDur = dur
			}
			report, err := testharness.TestExtension(ctx, testharness.TestOptions{
				Dir:          target,
				CassettePath: cassettePath,
			})
			if report != nil {
				_ = renderTestReport(cmd, opts, report)
			}
			if err != nil {
				return err
			}
			if strings.TrimSpace(fuzzDuration) != "" {
				dur := fuzzDur
				freport, ferr := testharness.FuzzExtension(ctx, testharness.FuzzOptions{Dir: target, Duration: dur})
				if freport != nil {
					_ = renderFuzzReport(cmd, opts, freport)
				}
				return ferr
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&cassettePath, "cassette", "", i18n.T(loc, "cli.plugin.test.flag.cassette"))
	cmd.Flags().StringVar(&fuzzDuration, "fuzz", "", "After cassettes pass, run the offline ABI mutation fuzzer for this duration, e.g. 10s (TP-IMP-0086)")
	return cmd
}

// cliPackResult is the `plugin pack` output (JSON-compatible with
// the legacy testharness.PackResult plus the ADR-CAND-04 tree root).
type cliPackResult struct {
	ExtensionID      string `json:"extension_id" yaml:"extension_id"`
	Version          string `json:"version" yaml:"version"`
	OutputPath       string `json:"output_path" yaml:"output_path"`
	SHA256           string `json:"sha256" yaml:"sha256"`
	TreeMerkleSHA256 string `json:"tree_merkle_sha256" yaml:"tree_merkle_sha256"`
	SizeBytes        int64  `json:"size_bytes" yaml:"size_bytes"`
	EntryCount       int    `json:"entry_count" yaml:"entry_count"`
	Status           string `json:"status" yaml:"status"`
}

type packSignOptions struct {
	keyFile  string
	keyID    string
	role     string
	signedAt string
}

// packExtensionCLI validates dir and packs via the unified tpkg
// canonical packer (ADR-CAND-04), self-verifying the tree.
func packExtensionCLI(ctx context.Context, dir, outPath string, sign packSignOptions) (*cliPackResult, error) {
	report, vm, _, err := testharness.ValidateExtensionDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	absDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "resolve extension directory", Cause: err}
	}
	var signers []tpkg.Signer
	if strings.TrimSpace(sign.keyFile) != "" {
		priv, kerr := loadEd25519PrivateKeyFile(sign.keyFile)
		if kerr != nil {
			return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "load signing key", Cause: kerr}
		}
		role := strings.TrimSpace(sign.role)
		if role == "" {
			role = tpkg.RoleEnterpriseSigner
		}
		signedAt := strings.TrimSpace(sign.signedAt)
		if signedAt == "" {
			signedAt = time.Now().UTC().Format(time.RFC3339)
		}
		signers = []tpkg.Signer{{KeyID: strings.TrimSpace(sign.keyID), Role: role, Key: priv, SignedAtUTC: signedAt}}
	}
	meta := builtin.EnvelopeMetaForManifest(vm)
	// TP-IMP-0086: stamp the authoring SDK declaration (tanpopo.sdk.json)
	// into the envelope when present so the packed ABI/SDK identity
	// travels with the artifact (BR-102-03, BR-103-03). SEC-0086-M2:
	// the envelope Category stays manifest-derived — a self-declared
	// sdk.json category must never overwrite signed metadata (the
	// legacy installer capability enum cannot express all 12
	// categories; category fidelity for non-legacy kinds is a
	// follow-up once the installer schema gains a category field).
	if prof, hasProf, perr := testharness.LoadSDKProfile(absDir); perr != nil {
		return nil, perr
	} else if hasProf && prof != nil {
		if strings.TrimSpace(prof.ABIVersion) != "" {
			meta.ABIVersion = strings.TrimSpace(prof.ABIVersion)
		}
		if strings.TrimSpace(prof.MinGatewayVersion) != "" {
			meta.MinGatewayVersion = strings.TrimSpace(prof.MinGatewayVersion)
		}
		if strings.TrimSpace(prof.SDKLanguage) != "" {
			lang := strings.TrimSpace(prof.SDKLanguage)
			if lang == testharness.SDKLanguageTS && prof.EffectiveTSProfile() == testharness.TSProfileAOT {
				lang = testharness.SDKLanguageTSAOT
			}
			ver := strings.TrimSpace(prof.SDKVersion)
			if ver == "" {
				ver = "1.1.0"
			}
			meta.SDKProfile = lang + "@" + ver
		}
	}
	packed, err := tpkg.PackFS(os.DirFS(absDir), ".", meta, signers)
	if err != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "pack canonical .tpkg tree", Cause: err}
	}
	if strings.TrimSpace(outPath) == "" {
		safeName := strings.TrimPrefix(vm.Manifest.Metadata.ID, "@")
		safeName = strings.ReplaceAll(safeName, "/", "-")
		outPath = filepath.Join(absDir, fmt.Sprintf("%s-%s.tpkg", safeName, vm.Manifest.Metadata.Version))
	}
	// Self-verify first: a failed check leaves no artifact behind.
	verifyOpts := tpkg.VerifyOptions{}
	if len(signers) > 0 {
		pub := signers[0].Key.Public().(ed25519.PublicKey)
		verifyOpts.TrustedKeys = map[string]tpkg.TrustedKey{signers[0].KeyID: {Role: signers[0].Role, PublicKey: pub}}
	} else {
		verifyOpts.SkipSignatureVerification = true
	}
	verified, verr := tpkg.VerifyArchive(bytes.NewReader(packed.ArchiveBytes), verifyOpts)
	if verr != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitContract, Message: "packed .tpkg failed Merkle self-verification", Cause: verr}
	}
	if mkErr := os.MkdirAll(filepath.Dir(outPath), 0o755); mkErr != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "create .tpkg output directory", Cause: mkErr}
	}
	if werr := os.WriteFile(outPath, packed.ArchiveBytes, 0o644); werr != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "write .tpkg archive", Cause: werr}
	}
	return &cliPackResult{
		ExtensionID:      report.ExtensionID,
		Version:          report.Version,
		OutputPath:       outPath,
		SHA256:           packed.ArchiveSHA256,
		TreeMerkleSHA256: verified.TreeMerkleSHA256,
		SizeBytes:        int64(len(packed.ArchiveBytes)),
		EntryCount:       len(verified.Files) + 1,
		Status:           "PACKED",
	}, nil
}

func newPackCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var outFile string
	var sign packSignOptions
	cmd := &cobra.Command{
		Use:   "pack [dir]",
		Short: i18n.T(loc, "cli.plugin.pack.short"),
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(loc, outputFormat(opts)); err != nil {
				return err
			}
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			res, err := packExtensionCLI(ctx, target, outFile, sign)
			if err != nil {
				return err
			}
			return renderPackResult(cmd, opts, res)
		},
	}
	cmd.Flags().StringVarP(&outFile, "out", "o", "", i18n.T(loc, "cli.plugin.pack.flag.out"))
	cmd.Flags().StringVar(&sign.keyFile, "sign-key-file", "", "Ed25519 private key file (PKCS#8 PEM or 32-byte seed) for manifest.sig.jcs.json signing")
	cmd.Flags().StringVar(&sign.keyID, "sign-key-id", "", "Key ID bound into the envelope signature (required with --sign-key-file)")
	cmd.Flags().StringVar(&sign.role, "sign-role", tpkg.RoleEnterpriseSigner, "Envelope signature role: OFFICIAL_ROOT | VERIFIED_PUBLISHER | ENTERPRISE_SIGNER")
	cmd.Flags().StringVar(&sign.signedAt, "signed-at", "", "RFC3339 UTC signing timestamp (default: now)")
	return cmd
}

// cliVerifyResult is the `plugin verify` output.
type cliVerifyResult struct {
	PackageID        string   `json:"package_id" yaml:"package_id"`
	Version          string   `json:"version" yaml:"version"`
	TreeMerkleSHA256 string   `json:"tree_merkle_sha256" yaml:"tree_merkle_sha256"`
	Unsigned         bool     `json:"unsigned" yaml:"unsigned"`
	VerifiedRoles    []string `json:"verified_roles" yaml:"verified_roles"`
	FileCount        int      `json:"file_count" yaml:"file_count"`
	TotalBytes       int64    `json:"total_bytes" yaml:"total_bytes"`
	Status           string   `json:"status" yaml:"status"`
}

func newVerifyCmd(opts Options) *cobra.Command {
	var pubKeyFile, keyID, role string
	var structureOnly bool
	cmd := &cobra.Command{
		Use:   "verify <file.tpkg>",
		Short: "Verify a .tpkg canonical JCS tree (ADR-CAND-04)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(resolveLocale(opts), outputFormat(opts)); err != nil {
				return err
			}
			res, err := verifyTpkgCLI(args[0], verifyCLIKeys{pubKeyFile: pubKeyFile, keyID: keyID, role: role, structureOnly: structureOnly})
			if err != nil {
				return err
			}
			return renderVerifyResult(cmd, opts, res)
		},
	}
	cmd.Flags().StringVar(&pubKeyFile, "pubkey-file", "", "Ed25519 public key PEM for envelope signature verification")
	cmd.Flags().StringVar(&keyID, "key-id", "", "Enrolled key ID for --pubkey-file")
	cmd.Flags().StringVar(&role, "role", tpkg.RoleEnterpriseSigner, "Enrolled key role: OFFICIAL_ROOT | VERIFIED_PUBLISHER | ENTERPRISE_SIGNER")
	cmd.Flags().BoolVar(&structureOnly, "structure-only", false, "Verify tree integrity without signature checks (unsigned reporting)")
	return cmd
}

type verifyCLIKeys struct {
	pubKeyFile    string
	keyID         string
	role          string
	structureOnly bool
}

func verifyTpkgCLI(path string, keys verifyCLIKeys) (*cliVerifyResult, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "stat .tpkg file", Cause: err}
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, &testharness.ExitError{Code: testharness.ExitSecurity, Message: ".tpkg verify target must be a regular non-symlink file"}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "open .tpkg file", Cause: err}
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, tpkg.MaxCompressedArchiveBytes+1))
	if err != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "read .tpkg file", Cause: err}
	}
	opts := tpkg.VerifyOptions{SkipSignatureVerification: keys.structureOnly}
	if strings.TrimSpace(keys.pubKeyFile) != "" {
		pub, kerr := loadEd25519PublicKeyFile(keys.pubKeyFile)
		if kerr != nil {
			return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "load public key", Cause: kerr}
		}
		role := strings.TrimSpace(keys.role)
		if role == "" {
			role = tpkg.RoleEnterpriseSigner
		}
		kid := strings.TrimSpace(keys.keyID)
		if kid == "" {
			return nil, &testharness.ExitError{Code: testharness.ExitValidation, Message: "--key-id is required with --pubkey-file (enrollment is keyed by key_id)"}
		}
		opts.TrustedKeys = map[string]tpkg.TrustedKey{kid: {Role: role, PublicKey: pub}}
		opts.SkipSignatureVerification = false
	}
	verified, verr := tpkg.VerifyArchive(bytes.NewReader(raw), opts)
	if verr != nil {
		return nil, &testharness.ExitError{Code: testharness.ExitContract, Message: ".tpkg verification failed", Cause: verr}
	}
	res := &cliVerifyResult{
		PackageID:        verified.Manifest.PackageID,
		Version:          verified.Manifest.Version,
		TreeMerkleSHA256: verified.TreeMerkleSHA256,
		Unsigned:         verified.Unsigned,
		FileCount:        len(verified.Files),
		TotalBytes:       verified.TotalBytes,
		Status:           "VERIFIED",
	}
	if res.Unsigned && !keys.structureOnly {
		res.Status = "UNVERIFIED_UNSIGNED"
	}
	for _, s := range verified.Signatures {
		if s.Verified {
			res.VerifiedRoles = append(res.VerifiedRoles, s.Role)
		}
	}
	if res.VerifiedRoles == nil {
		res.VerifiedRoles = []string{}
	}
	return res, nil
}

func renderVerifyResult(cmd *cobra.Command, opts Options, r *cliVerifyResult) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	_, _ = fmt.Fprintf(w, "PACKAGE\t%s\nVERSION\t%s\nTREE\t%s\nUNSIGNED\t%v\nROLES\t%s\nFILES\t%d\nBYTES\t%d\nSTATUS\t%s\n",
		testharness.SanitizeTerminalText(r.PackageID),
		testharness.SanitizeTerminalText(r.Version),
		r.TreeMerkleSHA256,
		r.Unsigned,
		strings.Join(r.VerifiedRoles, ","),
		r.FileCount,
		r.TotalBytes,
		r.Status,
	)
	return nil
}

func newMigrateCheckCmd(opts Options) *cobra.Command {
	loc := resolveLocale(opts)
	var (
		targetCore         string
		supportedContracts string
	)
	cmd := &cobra.Command{
		Use:   "migrate-check [dir]",
		Short: i18n.T(loc, "cli.plugin.migrate_check.short"),
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateOutputFormat(loc, outputFormat(opts)); err != nil {
				return err
			}
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			var supported []string
			for _, part := range strings.Split(supportedContracts, ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					supported = append(supported, trimmed)
				}
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			rep, err := testharness.MigrateCheckExtension(ctx, testharness.MigrateCheckOptions{
				Dir:                       target,
				TargetCoreVersion:         targetCore,
				SupportedContractVersions: supported,
			})
			if rep != nil {
				_ = renderMigrateCheckResult(cmd, opts, rep)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&targetCore, "target-core", "", i18n.T(loc, "cli.plugin.migrate_check.flag.target_core"))
	cmd.Flags().StringVar(&supportedContracts, "supported-contracts", "", i18n.T(loc, "cli.plugin.migrate_check.flag.supported_contracts"))
	return cmd
}

func outWriter(cmd *cobra.Command, opts Options) io.Writer {
	if opts.Stdout != nil {
		return opts.Stdout
	}
	if cmd != nil {
		return cmd.OutOrStdout()
	}
	return io.Discard
}

func renderStructured(w io.Writer, opts Options, v any) error {
	switch outputFormat(opts) {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	case "yaml":
		raw, err := yaml.Marshal(v)
		if err != nil {
			return err
		}
		_, err = w.Write(raw)
		return err
	default:
		return nil
	}
}

func renderScaffold(cmd *cobra.Command, opts Options, r *testharness.ScaffoldResult) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	loc := resolveLocale(opts)
	_, _ = fmt.Fprintln(w, i18n.T(loc, "cli.plugin.init.output",
		"id", testharness.SanitizeTerminalText(r.ExtensionID),
		"tier", testharness.SanitizeTerminalText(r.Tier),
		"dir", testharness.SanitizeTerminalText(r.OutputDir),
		"count", len(r.Files),
	))
	return nil
}

func renderValidate(cmd *cobra.Command, opts Options, r *testharness.ValidationReport) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	_, _ = fmt.Fprintf(w, "EXTENSION\t%s\nVERSION\t%s\nTIER\t%s\nSTATUS\t%s\n",
		testharness.SanitizeTerminalText(r.ExtensionID),
		testharness.SanitizeTerminalText(r.Version),
		r.ExecutionTier,
		r.Status,
	)
	if r.Entrypoint != "" {
		_, _ = fmt.Fprintf(w, "ENTRYPOINT\t%s (sha256:%s)\n",
			testharness.SanitizeTerminalText(r.Entrypoint), r.EntrypointSHA256)
	}
	return nil
}

func renderTestReport(cmd *cobra.Command, opts Options, r *testharness.TestReport) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	_, _ = fmt.Fprintf(w, "CASE\tCAPABILITY\tSTATUS\tDURATION_MS\n")
	for _, c := range r.Cases {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%d\n",
			testharness.SanitizeTerminalText(c.CaseID),
			c.Capability,
			c.Status,
			c.DurationMs,
		)
	}
	keys := make([]string, 0, len(r.CapabilityBadges))
	for k := range r.CapabilityBadges {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		var parts []string
		for _, k := range keys {
			parts = append(parts, k+"="+r.CapabilityBadges[k])
		}
		_, _ = fmt.Fprintf(w, "BADGES\t%s\n", strings.Join(parts, " "))
	}
	loc := resolveLocale(opts)
	_, _ = fmt.Fprintf(w, "SUMMARY\t%s\n",
		i18n.T(loc, "cli.plugin.test.summary", "status", r.Status, "passed", r.CasesPassed, "failed", r.CasesFailed, "duration", r.DurationMs))
	return nil
}

func renderPackResult(cmd *cobra.Command, opts Options, r *cliPackResult) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	_, _ = fmt.Fprintf(w, "PACKED\t%s\nARCHIVE\t%s\nSHA256\t%s\nTREE\t%s\nBYTES\t%d\nENTRIES\t%d\n",
		testharness.SanitizeTerminalText(r.ExtensionID),
		testharness.SanitizeTerminalText(r.OutputPath),
		r.SHA256,
		r.TreeMerkleSHA256,
		r.SizeBytes,
		r.EntryCount,
	)
	return nil
}

func renderMigrateCheckResult(cmd *cobra.Command, opts Options, r *testharness.MigrateCheckReport) error {
	w := outWriter(cmd, opts)
	if fmtName := outputFormat(opts); fmtName == "json" || fmtName == "yaml" {
		return renderStructured(w, opts, r)
	}
	_, _ = fmt.Fprintf(w, "EXTENSION\t%s\nCONTRACT\t%s\nCORE_RANGE\t%s\nTARGET_CORE\t%s\nSTATUS\t%s\n",
		testharness.SanitizeTerminalText(r.ExtensionID),
		testharness.SanitizeTerminalText(r.ContractVersion),
		testharness.SanitizeTerminalText(r.CoreVersionRange),
		testharness.SanitizeTerminalText(r.TargetCoreVersion),
		r.Status,
	)
	for _, f := range r.Findings {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", f.Severity, f.Code, testharness.SanitizeTerminalText(f.Message))
	}
	return nil
}
