package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Absense4C53/aak/internal/config"
)

func checkLegacyConfig(project string) error {
	legacy := filepath.Join(project, "aak.config.mk")
	if _, err := os.Lstat(legacy); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	toml := filepath.Join(project, "aak.toml")
	if _, err := os.Lstat(toml); err == nil {
		return fmt.Errorf("%s is no longer supported and conflicts with %s; remove the old file after verifying the TOML project (see README: Migrating from aak.config.mk)", legacy, toml)
	} else if !os.IsNotExist(err) {
		return err
	}
	return fmt.Errorf("%s is no longer supported; migrate the project manually to aak.toml (see README: Migrating from aak.config.mk); AAK did not modify the project", legacy)
}

func checkTOMLConfig(project string) error {
	if err := checkLegacyConfig(project); err != nil {
		return err
	}
	path := filepath.Join(project, "aak.toml")
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return fmt.Errorf("%s not found; run aak init or create an aak.toml project configuration", path)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("project configuration %q must be a regular file", path)
	}
	return nil
}

func selectTOMLBuild(project, goal, design, profile string) (config.Configuration, error) {
	switch goal {
	case "doctor", "check", "dflow", "synth", "netlist":
	default:
		return config.Configuration{}, fmt.Errorf("%s is not implemented for aak.toml projects", goal)
	}
	p, err := config.Load(project)
	if err != nil {
		return config.Configuration{}, err
	}
	c, err := p.Select(design, profile)
	if err != nil {
		return c, err
	}
	if goal == "dflow" && c.Flow != "dataflow" {
		return c, fmt.Errorf("aak.toml: dflow requires flow = \"dataflow\" in designs.%s", c.DesignName)
	}
	if goal == "netlist" && c.NetlistTech == "" {
		return c, fmt.Errorf("aak.toml: set netlist_tech for design %s (profile %s)", c.DesignName, c.ProfileName)
	}
	return c, validateACTEnvironment()
}

func validateACTEnvironment() error {
	for _, arg := range strings.Fields(os.Getenv("ACT_STD_CMDLINE")) {
		if arg == "-cnf" || strings.HasPrefix(arg, "-cnf=") {
			return fmt.Errorf("remove -cnf from ACT_STD_CMDLINE and use act_configs in aak.toml")
		}
	}
	for _, path := range strings.Split(os.Getenv("ACT_PATH"), ":") {
		if !makePath.MatchString("/" + path) {
			return fmt.Errorf("unsupported ACT_PATH component %q", path)
		}
	}
	for _, name := range []string{"ACT_HOME", "CAD_HOME", "ACT_TECH"} {
		if value := os.Getenv(name); !makePath.MatchString("/" + value) {
			return fmt.Errorf("unsupported %s value %q", name, value)
		}
	}
	return nil
}

// The plan uses immediate Make literals. Flag values contain one shell-quoted
// word per argv element. Recipe expansion supplies embedded newlines.
func makeArgv(args []string) string {
	escape := strings.NewReplacer("$", "$$", "#", "$(aak_hash)")
	words := make([]string, len(args))
	for i, arg := range args {
		word := "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
		words[i] = strings.ReplaceAll(escape.Replace(word), "\n", "'\"$(aak_nl)\"'")
	}
	return strings.Join(words, " ")
}

func makePlan(c config.Configuration, buildDir, report string) string {
	var plan strings.Builder
	plan.WriteString("override aak_plan := 1\naak_hash := \\#\naak_nl := $$aak_nl\n")
	set := func(name, literal string) {
		fmt.Fprintf(&plan, "override %s := %s\n", name, literal)
	}
	set("aak_build_dir", buildDir)
	set("aak_report", report)
	set("aak_plan_chp", "")
	set("aak_plan_prs", "")
	set("SOURCE", c.Source)
	set("TOP", c.Top)
	set("FLOW", c.Flow)
	set("SYNTH_MODE", c.SynthMode)
	set("CHANNEL", c.Channel)
	set("DECOMP_TOP", c.DecompTop)
	set("PRS_TOP", c.PRSTop)
	set("PRS_REFINE", fmt.Sprint(*c.PRSRefine))
	set("NETLIST_TECH", c.NetlistTech)
	set("ACT_CONFIGS", strings.Join(c.ActConfigs, " "))
	set("CONFIG_DEPS", strings.Join(c.ConfigDeps, " "))
	set("ACT_FLAGS", makeArgv(c.ActFlags))
	set("DFLOW_FLAGS", makeArgv(c.DflowFlags))
	set("DECOMP_FLAGS", makeArgv(c.DecompFlags))
	set("SYNTH_FLAGS", makeArgv(c.SynthFlags))
	set("NETLIST_FLAGS", makeArgv(c.NetlistFlags))
	return plan.String()
}

func runTOMLMake(ctx context.Context, project, goal string, c config.Configuration, stdin *os.File, stdout, stderr io.Writer) error {
	scope := buildScope{c.DesignName, c.ProfileName}
	buildDir := filepath.Join(project, filepath.Join(scope.components()...))
	var locks []*os.File
	if goal != "doctor" {
		root, err := openProjectRoot(project)
		if err != nil {
			return err
		}
		defer root.Close()
		projectLock, err := lockProject(ctx, root, syscall.LOCK_SH)
		if err != nil {
			return err
		}
		defer projectLock.Close()
		comboLock, err := prepareBuildCombination(ctx, root, scope)
		if err != nil {
			return err
		}
		defer comboLock.Close()
		// Make inherits both descriptors. If the CLI is killed before it
		// can supervise shutdown, live build processes still own the locks.
		locks = []*os.File{projectLock, comboLock}
	}
	temp, err := newPlanDirectory()
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	plan, report := filepath.Join(temp, "plan.mk"), filepath.Join(temp, "products")
	if err := runBuildPlan(ctx, project, plan, makePlan(c, buildDir, report), locks, stdin, stdout, stderr, []string{goal}); err != nil {
		return err
	}
	if goal == "doctor" {
		return nil
	}
	data, err := os.ReadFile(report)
	if err != nil {
		return fmt.Errorf("read build products: %w", err)
	}
	primary := strings.SplitN(string(data), "\n", 2)[0]
	if !makePath.MatchString(primary) {
		return fmt.Errorf("invalid build product path %q", primary)
	}
	if goal == "synth" || goal == "netlist" {
		_, err = fmt.Fprintln(stdout, primary)
	}
	return err
}

func newPlanDirectory() (string, error) {
	if !makePath.MatchString(os.TempDir()) {
		return "", fmt.Errorf("unsupported temporary directory %q", os.TempDir())
	}
	return os.MkdirTemp("", "aak-plan-")
}

func runBuildPlan(ctx context.Context, project, plan, content string, locks []*os.File, stdin *os.File, stdout, stderr io.Writer, goals []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	backend, err := releaseBackend()
	if err != nil {
		return fmt.Errorf("release Make backend: %w", err)
	}
	if err := os.WriteFile(plan, []byte(content), 0600); err != nil {
		return err
	}
	args := append([]string{"-f", plan, "-f", backend, "--"}, goals...)
	return runBackend(ctx, project, stdin, stdout, stderr, locks, args...)
}
