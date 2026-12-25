// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/socket"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/spf13/cobra"
)

// newEnvToolchainManager creates the local fallback toolchain.Manager when
// blitzd is not running or --config overrides the config directory (a seam
// for tests; Implements: ENV-08).
var newEnvToolchainManager = toolchain.NewManager

// envDaemonClient attaches to the running service's EnvironmentService when
// available and no --config override is active, returning nil to trigger the
// local pkg/toolchain fallback (a seam for tests; Implements: ENV-08).
var envDaemonClient = func(g *globalFlags) *client.EnvironmentClient {
	if g.config != "" {
		return nil
	}
	sock := socket.DefaultSocket()
	if !socket.Running(sock) {
		return nil
	}
	return client.AttachEnvironment(sock)
}

// envPinAliases matches the language/runtime aliases accepted by
// EnvironmentService.SetWorkspaceVersions alongside catalog tool IDs
// (Implements: ENV-04, ENV-08).
var envPinAliases = map[string]bool{
	"go":         true,
	"golang":     true,
	"node":       true,
	"nodejs":     true,
	"typescript": true,
	"ts":         true,
	"python":     true,
	"py":         true,
	"rust":       true,
	"r":          true,
	"starlark":   true,
}

// envStatusOutput is the JSON payload printed by `blitz env [--json]` and
// `blitz env status --json` (Implements: ENV-08).
type envStatusOutput struct {
	WorkspaceDir  string          `json:"workspace_dir"`
	PreferSandbox bool            `json:"prefer_sandbox"`
	ToolsDir      string          `json:"tools_dir"`
	BinDir        string          `json:"bin_dir"`
	Tools         []envToolOutput `json:"tools"`
}

// envToolOutput describes one Blitz-supported language server or runtime in
// `blitz env status` output (Implements: ENV-08).
type envToolOutput struct {
	ID                  string   `json:"id"`
	DisplayName         string   `json:"display_name"`
	Kind                string   `json:"kind"`
	Language            string   `json:"language"`
	Detected            bool     `json:"detected"`
	Status              string   `json:"status"`
	Source              string   `json:"source"`
	ResolvedPath        string   `json:"resolved_path,omitempty"`
	InstalledVersion    string   `json:"installed_version,omitempty"`
	PinnedVersion       string   `json:"pinned_version,omitempty"`
	PinSource           string   `json:"pin_source,omitempty"`
	InstalledVersions   []string `json:"installed_versions,omitempty"`
	MissingPrerequisite string   `json:"missing_prerequisite,omitempty"`
	InstallCommand      string   `json:"install_command,omitempty"`
}

// newEnvCommand implements `blitz env` and its subcommands (`status`,
// `install`, `uninstall`, `pin`, `unpin`) for workspace toolchain visibility
// and isolated ~/.blitz sandbox installation
// (.agents/specs/021-environment-toolchain.md; Implements: ENV-08).
func newEnvCommand(g *globalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "env",
		Short: "Inspect and manage workspace language servers and toolchains (~/.blitz)",
		Long: `Inspect workspace-detected language servers and runtimes, install or remove
isolated toolchains under ~/.blitz, and pin per-workspace tool versions.`,
		Example: `  blitz env
  blitz env status --json
  blitz env install gopls
  blitz env install node@22.14.0
  blitz env install --all
  blitz env uninstall gopls
  blitz env pin node 22.14.0
  blitz env unpin node`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runEnvStatus(cmd, g, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print environment status as JSON")
	cmd.AddCommand(
		newEnvStatusCommand(g),
		newEnvInstallCommand(g),
		newEnvUninstallCommand(g),
		newEnvPinCommand(g),
		newEnvUnpinCommand(g),
	)
	return cmd
}

func newEnvStatusCommand(g *globalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show workspace-detected and supported language servers and runtimes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runEnvStatus(cmd, g, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print environment status as JSON")
	return cmd
}

func newEnvInstallCommand(g *globalFlags) *cobra.Command {
	var installAll bool
	cmd := &cobra.Command{
		Use:               "install [tool[@version]]",
		Short:             "Install a language server or runtime into ~/.blitz (or --all missing workspace tools)",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeEnvToolIDs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runEnvInstall(cmd, g, args, installAll)
		},
	}
	cmd.Flags().BoolVarP(&installAll, "all", "a", false, "Install all missing or version-mismatched workspace-detected tools into ~/.blitz")
	return cmd
}

func newEnvUninstallCommand(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:               "uninstall <tool>[@version]",
		Aliases:           []string{"remove", "rm"},
		Short:             "Remove a ~/.blitz-managed language server or runtime",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeEnvToolIDs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runEnvUninstall(cmd, g, args[0])
		},
	}
}

func newEnvPinCommand(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:               "pin <tool> <version>",
		Short:             "Pin a tool or runtime version in this workspace's [toolchain.versions]",
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeEnvPinTargets,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runEnvPin(cmd, g, args[0], args[1])
		},
	}
}

func newEnvUnpinCommand(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:               "unpin <tool>",
		Short:             "Clear a workspace [toolchain.versions] pin for a tool or runtime",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeEnvPinTargets,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runEnvUnpin(cmd, g, args[0])
		},
	}
}

func completeEnvToolIDs(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	specs := toolchain.Catalog()
	ids := make([]string, 0, len(specs))
	for _, s := range specs {
		ids = append(ids, string(s.ID))
	}
	return ids, cobra.ShellCompDirectiveNoFileComp
}

func completeEnvPinTargets(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	ids, dir := completeEnvToolIDs(cmd, args, toComplete)
	for alias := range envPinAliases {
		if !slices.Contains(ids, alias) {
			ids = append(ids, alias)
		}
	}
	slices.Sort(ids)
	return ids, dir
}

func resolveEnvWorkspace(g *globalFlags) (string, *config.Config, error) {
	cfg, err := loadConfig(g)
	if err != nil {
		return "", nil, err
	}
	dir, err := workspaceDir(g)
	if err != nil {
		return "", nil, withCode(exitUsage, fmt.Errorf("cannot resolve workspace directory: %w", err))
	}
	return dir, cfg, nil
}

func fetchEnvStatus(ctx context.Context, g *globalFlags, dir string, cfg *config.Config) (envStatusOutput, error) {
	if ec := envDaemonClient(g); ec != nil {
		resp, err := ec.CheckEnvironment(ctx, dir)
		if err != nil {
			return envStatusOutput{}, err
		}
		return statusFromProto(dir, resp), nil
	}
	states, err := newEnvToolchainManager().CheckWorkspace(dir, cfg)
	if err != nil {
		return envStatusOutput{}, err
	}
	return statusFromStates(dir, cfg, states), nil
}

func runEnvStatus(cmd *cobra.Command, g *globalFlags, asJSON bool) error {
	dir, cfg, err := resolveEnvWorkspace(g)
	if err != nil {
		return err
	}
	status, err := fetchEnvStatus(cmd.Context(), g, dir, cfg)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), status)
	}
	return writeEnvStatusTable(cmd.OutOrStdout(), status)
}

func writeEnvStatusTable(out io.Writer, status envStatusOutput) error {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
		i18n.T("env.cli_col_tool"),
		i18n.T("env.cli_col_detected"),
		i18n.T("env.cli_col_status"),
		i18n.T("env.cli_col_source"),
		i18n.T("env.cli_col_version"),
		i18n.T("env.cli_col_pin"),
	)
	needsInstall := false
	for _, t := range orderedEnvTools(status.Tools) {
		detected := "-"
		if t.Detected {
			detected = i18n.T("env.cli_detected_yes")
			if t.Status != string(toolchain.StatusReady) {
				needsInstall = true
			}
		}
		ver := cmp.Or(t.InstalledVersion, "-")
		pin := formatEnvPin(t.PinnedVersion, t.PinSource)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			t.ID,
			detected,
			envStatusLabel(t.Status),
			envSourceLabel(t.Source),
			ver,
			pin,
		)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if needsInstall {
		fmt.Fprintln(out, i18n.T("env.cli_install_hint"))
	}
	return nil
}

func orderedEnvTools(tools []envToolOutput) []envToolOutput {
	ordered := make([]envToolOutput, 0, len(tools))
	for _, t := range tools {
		if t.Detected {
			ordered = append(ordered, t)
		}
	}
	for _, t := range tools {
		if !t.Detected {
			ordered = append(ordered, t)
		}
	}
	return ordered
}

func formatEnvPin(version, source string) string {
	if version == "" {
		return "-"
	}
	if source == "" {
		return version
	}
	return version + " (" + source + ")"
}

func envStatusLabel(status string) string {
	switch status {
	case string(toolchain.StatusReady):
		return i18n.T("env.cli_status_ready")
	case string(toolchain.StatusVersionMismatch):
		return i18n.T("env.cli_status_version_mismatch")
	default:
		return i18n.T("env.cli_status_missing")
	}
}

func envSourceLabel(source string) string {
	switch source {
	case string(toolchain.SourceBlitzSandbox):
		return i18n.T("env.cli_source_sandbox")
	case string(toolchain.SourceSystemPath):
		return i18n.T("env.cli_source_system")
	default:
		return i18n.T("env.cli_source_missing")
	}
}

type envInstallTarget struct {
	toolID  string
	version string
}

func runEnvInstall(cmd *cobra.Command, g *globalFlags, args []string, installAll bool) error {
	dir, cfg, err := resolveEnvWorkspace(g)
	if err != nil {
		return err
	}
	targets, err := resolveEnvInstallTargets(cmd.Context(), g, dir, cfg, args, installAll)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), i18n.T("env.cli_all_ready"))
		return nil
	}
	for _, target := range targets {
		if err := installOneEnvTool(cmd, g, dir, cfg, target); err != nil {
			return err
		}
	}
	return nil
}

func resolveEnvInstallTargets(ctx context.Context, g *globalFlags, dir string, cfg *config.Config, args []string, installAll bool) ([]envInstallTarget, error) {
	if installAll && len(args) > 0 {
		return nil, withCode(exitUsage, errors.New("cannot combine --all with a tool argument"))
	}
	if !installAll && len(args) == 0 {
		return nil, withCode(exitUsage, errors.New("specify a tool to install (e.g. 'blitz env install gopls') or pass --all"))
	}
	if !installAll {
		toolID, ver, err := parseEnvToolSpec(args[0])
		if err != nil {
			return nil, err
		}
		return []envInstallTarget{{toolID: toolID, version: ver}}, nil
	}
	status, err := fetchEnvStatus(ctx, g, dir, cfg)
	if err != nil {
		return nil, err
	}
	var targets []envInstallTarget
	for _, t := range status.Tools {
		if t.Detected && t.Status != string(toolchain.StatusReady) {
			targets = append(targets, envInstallTarget{toolID: t.ID, version: t.PinnedVersion})
		}
	}
	return targets, nil
}

func installOneEnvTool(cmd *cobra.Command, g *globalFlags, dir string, cfg *config.Config, target envInstallTarget) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	if ec := envDaemonClient(g); ec != nil {
		tool, err := ec.InstallTool(ctx, dir, target.toolID, target.version, func(ev *pb.InstallToolEvent) {
			if ev == nil || ev.GetPhase() == pb.InstallPhase_INSTALL_PHASE_DONE || ev.GetPhase() == pb.InstallPhase_INSTALL_PHASE_FAILED {
				return
			}
			writeEnvProgress(errOut, protoPhaseName(ev.GetPhase()), ev.GetMessage(), int(ev.GetProgressPercent()))
		})
		if err != nil {
			return err
		}
		writeEnvInstalled(out, target.toolID, tool.GetInstalledVersion(), tool.GetResolvedPath())
		return nil
	}

	mgr := newEnvToolchainManager()
	state, err := mgr.Install(ctx, cfg, target.toolID, target.version, func(ev toolchain.InstallEvent) {
		if ev.Phase == toolchain.PhaseDone || ev.Phase == toolchain.PhaseFailed {
			return
		}
		writeEnvProgress(errOut, string(ev.Phase), ev.Message, installEventPercent(ev))
	})
	if err != nil {
		return err
	}
	writeEnvInstalled(out, target.toolID, state.ActiveVersion, state.BinaryPath)
	return nil
}

func writeEnvProgress(w io.Writer, phase, message string, pct int) {
	msg := strings.TrimSpace(message)
	if msg == "" {
		return
	}
	if pct > 0 {
		fmt.Fprintln(w, i18n.T("env.cli_progress_pct", "phase", phase, "percent", pct, "message", msg))
		return
	}
	fmt.Fprintln(w, i18n.T("env.cli_progress", "phase", phase, "message", msg))
}

func writeEnvInstalled(w io.Writer, toolID, version, path string) {
	resolved := cmp.Or(path, "~/.blitz")
	if version != "" {
		fmt.Fprintln(w, i18n.T("env.cli_installed", "tool", toolID, "version", version, "path", resolved))
		return
	}
	fmt.Fprintln(w, i18n.T("env.cli_installed_no_ver", "tool", toolID, "path", resolved))
}

func installEventPercent(ev toolchain.InstallEvent) int {
	if ev.TotalBytes <= 0 || ev.BytesDownloaded <= 0 {
		return 0
	}
	pct := int((ev.BytesDownloaded * 100) / ev.TotalBytes)
	if pct > 100 {
		return 100
	}
	return pct
}

func runEnvUninstall(cmd *cobra.Command, g *globalFlags, rawSpec string) error {
	toolID, version, err := parseEnvToolSpec(rawSpec)
	if err != nil {
		return err
	}
	dir, cfg, err := resolveEnvWorkspace(g)
	if err != nil {
		return err
	}
	if ec := envDaemonClient(g); ec != nil {
		if err := ec.UninstallTool(cmd.Context(), dir, toolID, version); err != nil {
			return err
		}
	} else {
		if err := newEnvToolchainManager().Uninstall(cmd.Context(), cfg, toolID, version); err != nil {
			return err
		}
	}
	if version != "" {
		fmt.Fprintln(cmd.OutOrStdout(), i18n.T("env.cli_uninstalled_ver", "tool", toolID, "version", version))
		return nil
	}
	fmt.Fprintln(cmd.OutOrStdout(), i18n.T("env.cli_uninstalled", "tool", toolID))
	return nil
}

func runEnvPin(cmd *cobra.Command, g *globalFlags, rawTool, rawVersion string) error {
	tool, err := validateEnvPinTool(rawTool)
	if err != nil {
		return err
	}
	ver := strings.TrimSpace(rawVersion)
	if err := toolchain.ValidateVersion(ver); err != nil {
		return withCode(exitUsage, fmt.Errorf("invalid version %q: %w", rawVersion, err))
	}
	dir, cfg, err := resolveEnvWorkspace(g)
	if err != nil {
		return err
	}
	if err := saveWorkspaceVersionPin(cmd.Context(), g, dir, cfg, tool, ver); err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), i18n.T("env.cli_pinned", "tool", tool, "version", ver, "dir", dir))
	return nil
}

func runEnvUnpin(cmd *cobra.Command, g *globalFlags, rawTool string) error {
	tool, err := validateEnvPinTool(rawTool)
	if err != nil {
		return err
	}
	dir, cfg, err := resolveEnvWorkspace(g)
	if err != nil {
		return err
	}
	if err := saveWorkspaceVersionPin(cmd.Context(), g, dir, cfg, tool, ""); err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), i18n.T("env.cli_unpinned", "tool", tool, "dir", dir))
	return nil
}

func saveWorkspaceVersionPin(ctx context.Context, g *globalFlags, dir string, cfg *config.Config, tool, version string) error {
	versions := map[string]string{tool: version}
	if ec := envDaemonClient(g); ec != nil {
		return ec.SetWorkspaceVersions(ctx, dir, nil, versions)
	}
	cfgDir := cmp.Or(cfg.Dir, config.ConfigDir(g.config))
	wsSettingsDir := config.WorkspaceSettingsDir(cfgDir, dir)
	if wsSettingsDir == "" {
		return errors.New("cannot resolve workspace settings directory")
	}
	wsEnvPath := filepath.Join(wsSettingsDir, ".env.toml")
	return config.SaveToolchainSettings(wsEnvPath, nil, versions)
}

func parseEnvToolSpec(raw string) (toolID, version string, err error) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return "", "", withCode(exitUsage, errors.New("tool name is required"))
	}
	idPart, verPart, hasAt := strings.Cut(spec, "@")
	toolID = strings.TrimSpace(idPart)
	if _, ok := toolchain.LookupTool(toolID); !ok {
		return "", "", withCode(exitUsage, fmt.Errorf("unknown tool %q (supported: %s)", toolID, supportedEnvToolList()))
	}
	if hasAt {
		version = strings.TrimSpace(verPart)
		if err := toolchain.ValidateVersion(version); err != nil {
			return "", "", withCode(exitUsage, fmt.Errorf("invalid version in %q: %w", raw, err))
		}
	}
	return toolID, version, nil
}

func validateEnvPinTool(raw string) (string, error) {
	tool := strings.ToLower(strings.TrimSpace(raw))
	if tool == "" {
		return "", withCode(exitUsage, errors.New("tool name is required"))
	}
	if _, ok := toolchain.LookupTool(tool); ok || envPinAliases[tool] {
		return tool, nil
	}
	return "", withCode(exitUsage, fmt.Errorf("unknown tool %q (supported: %s)", raw, supportedEnvToolList()))
}

func supportedEnvToolList() string {
	specs := toolchain.Catalog()
	ids := make([]string, 0, len(specs))
	for _, s := range specs {
		ids = append(ids, string(s.ID))
	}
	return strings.Join(ids, ", ")
}

func statusFromStates(dir string, cfg *config.Config, states []toolchain.ToolState) envStatusOutput {
	out := envStatusOutput{
		WorkspaceDir:  dir,
		PreferSandbox: cfg == nil || cfg.Toolchain.PreferSandboxEnabled(),
		ToolsDir:      config.ToolsDir(cfg),
		BinDir:        config.BinDir(cfg),
		Tools:         make([]envToolOutput, 0, len(states)),
	}
	for _, st := range states {
		out.Tools = append(out.Tools, envToolOutput{
			ID:                  string(st.Spec.ID),
			DisplayName:         st.Spec.DisplayName,
			Kind:                string(st.Spec.Kind),
			Language:            st.Spec.Language,
			Detected:            st.Detected,
			Status:              string(st.Status),
			Source:              string(st.Source),
			ResolvedPath:        st.BinaryPath,
			InstalledVersion:    st.ActiveVersion,
			PinnedVersion:       st.PinnedVersion,
			PinSource:           st.PinSource,
			InstalledVersions:   slices.Clone(st.InstalledVersions),
			MissingPrerequisite: st.PrerequisiteMissing,
			InstallCommand:      st.Spec.DefaultInstallHint,
		})
	}
	return out
}

func statusFromProto(dir string, resp *pb.CheckEnvironmentResponse) envStatusOutput {
	out := envStatusOutput{
		WorkspaceDir:  dir,
		PreferSandbox: resp.GetPreferSandbox(),
		ToolsDir:      resp.GetToolsDir(),
		BinDir:        resp.GetBinDir(),
		Tools:         make([]envToolOutput, 0, len(resp.GetTools())),
	}
	for _, t := range resp.GetTools() {
		out.Tools = append(out.Tools, envToolOutput{
			ID:                  t.GetId(),
			DisplayName:         t.GetDisplayName(),
			Kind:                protoKindName(t.GetKind()),
			Language:            t.GetLanguage(),
			Detected:            t.GetDetectedInWorkspace(),
			Status:              protoStatusName(t.GetStatus()),
			Source:              protoSourceName(t.GetSource()),
			ResolvedPath:        t.GetResolvedPath(),
			InstalledVersion:    t.GetInstalledVersion(),
			PinnedVersion:       t.GetPinnedVersion(),
			PinSource:           t.GetPinSource(),
			InstalledVersions:   slices.Clone(t.GetInstalledVersions()),
			MissingPrerequisite: t.GetMissingPrerequisite(),
			InstallCommand:      t.GetInstallCommand(),
		})
	}
	return out
}

var (
	protoKindNames = map[pb.ToolKind]string{
		pb.ToolKind_TOOL_KIND_LSP:     string(toolchain.KindLSP),
		pb.ToolKind_TOOL_KIND_RUNTIME: string(toolchain.KindRuntime),
	}
	protoStatusNames = map[pb.ToolStatus]string{
		pb.ToolStatus_TOOL_STATUS_READY:            string(toolchain.StatusReady),
		pb.ToolStatus_TOOL_STATUS_VERSION_MISMATCH: string(toolchain.StatusVersionMismatch),
	}
	protoSourceNames = map[pb.ToolSource]string{
		pb.ToolSource_TOOL_SOURCE_BLITZ_SANDBOX: string(toolchain.SourceBlitzSandbox),
		pb.ToolSource_TOOL_SOURCE_SYSTEM_PATH:   string(toolchain.SourceSystemPath),
	}
	protoPhaseNames = map[pb.InstallPhase]string{
		pb.InstallPhase_INSTALL_PHASE_DOWNLOADING:    string(toolchain.PhaseDownloading),
		pb.InstallPhase_INSTALL_PHASE_VERIFYING:      string(toolchain.PhaseVerifying),
		pb.InstallPhase_INSTALL_PHASE_INSTALLING:     string(toolchain.PhaseInstalling),
		pb.InstallPhase_INSTALL_PHASE_RESTARTING_LSP: string(toolchain.PhaseRestartingLSP),
		pb.InstallPhase_INSTALL_PHASE_DONE:           string(toolchain.PhaseDone),
		pb.InstallPhase_INSTALL_PHASE_FAILED:         string(toolchain.PhaseFailed),
	}
)

func protoKindName(k pb.ToolKind) string { return protoKindNames[k] }

func protoStatusName(s pb.ToolStatus) string {
	return cmp.Or(protoStatusNames[s], string(toolchain.StatusMissing))
}

func protoSourceName(s pb.ToolSource) string {
	return cmp.Or(protoSourceNames[s], string(toolchain.SourceNone))
}

func protoPhaseName(p pb.InstallPhase) string {
	return cmp.Or(protoPhaseNames[p], string(toolchain.PhaseInstalling))
}
