# Run make doctor, make check, or make test. The build directory is disposable.
.DEFAULT_GOAL := all
.SHELLFLAGS := -eu -c
include config.mk

ifeq ($(filter grouped-target,$(.FEATURES)),)
$(error GNU Make 4.3 or newer is required)
endif
ifneq ($(words $(filter $(FLOW),chp dataflow prs) $(filter $(SYNTH_MODE),ring decomp)),2)
$(error Set FLOW to chp, dataflow or prs and SYNTH_MODE to ring or decomp)
endif
ifneq ($(filter netlist,$(MAKECMDGOALS)),)
ifeq ($(strip $(NETLIST_TECH)),)
$(error Set NETLIST_TECH in config.mk or pass it to make netlist as an ACT technology name or an absolute configuration directory)
endif
endif
ifneq ($(filter clean,$(MAKECMDGOALS)),)
ifneq ($(filter-out clean doctor,$(MAKECMDGOALS)),)
$(error Run make clean separately from build and test goals)
endif
endif

tool_path := $(if $(ACT_HOME),$(ACT_HOME)/bin:)$(PATH)
export ACT_HOME
export PATH := $(tool_path)
empty :=
space := $(empty) $(empty)
quote = '$(subst ','"'"',$(1))'
project_path := $(subst $(space),:,$(abspath . $(subst :, ,$(ACT_PATH))))
act_flags = $(ACT_FLAGS) $(foreach cfg,$(ACT_CONFIGS),-cnf=$(call quote,$(abspath $(cfg))))
source := $(abspath $(SOURCE))

tests := $(basename $(notdir $(wildcard tests/*_test.act)))
chp_tests := $(filter-out %_prs_test,$(tests))
prs_tests := $(filter %_prs_test,$(tests))
test_goals := $(addprefix test-,$(tests))
chp_goals := $(addprefix test-,$(chp_tests))
prs_goals := $(addprefix test-,$(prs_tests))

.PHONY: all doctor check sim dflow synth sim-prs test netlist clean $(test_goals)
all: test
sim: test-$(SIM_TEST)
sim-prs: test-$(PRS_TEST)
test: $(test_goals)
	@test -n '$(tests)' || { echo 'No tests matching tests/*_test.act' >&2; exit 1; }

doctor:
	@test -d "$(ACT_HOME)/act" && test -n "$(ACT_HOME)" || { echo 'Set ACT_HOME to an installed ACT toolchain' >&2; exit 1; }
	@for tool in adepend actflat actsim timeout $(if $(filter-out prs,$(FLOW)),synth2) $(if $(filter dataflow,$(FLOW)),dflowmap); do \
		command -v "$$tool" || { echo "Missing tool: $$tool" >&2; exit 1; }; \
	done
	@if test -f "$(ACT_HOME)/actflow_git_rev"; then cat "$(ACT_HOME)/actflow_git_rev"; fi

clean:
	rm -rf -- build

ifneq ($(filter-out clean doctor,$(or $(MAKECMDGOALS),all)),)

# Keep incompatible tool, configuration and command-line variants apart.
key_vars := SOURCE TOP FLOW SYNTH_MODE CHANNEL DECOMP_TOP PRS_TOP PRS_REFINE \
	ACT_HOME ACT_STD_CMDLINE ACT_CONFIGS CONFIG_DEPS ACT_FLAGS SYNTH_FLAGS DECOMP_FLAGS \
	DFLOW_FLAGS NETLIST_TECH NETLIST_FLAGS
key := $(shell PATH=$(call quote,$(tool_path)); export PATH; \
	{ printf '%s\n' $(foreach var,$(key_vars),$(call quote,$(var)=$($(var)))) $(call quote,$(project_path)); \
	  for tool in adepend actflat actsim synth2 dflowmap prs2net yosys abc; do \
		if path=$$(command -v "$$tool"); then stat -Lc '%n %s %y %z' "$$path"; fi; \
	  done; \
	  if test -f $(call quote,$(ACT_HOME)/actflow_git_rev); then cat $(call quote,$(ACT_HOME)/actflow_git_rev); fi; \
	  for dir in $(call quote,$(ACT_HOME)/conf) $(call quote,$(ACT_HOME)/lib) $(call quote,$(ACT_HOME)/act); do \
		if test -n $(call quote,$(ACT_HOME)) && test -d "$$dir"; then \
			find -L "$$dir" -type f -printf '%p %s %T@ %C@\n' | LC_ALL=C sort; \
		fi; \
	  done; } | sha256sum | cut -c1-16)
ifeq ($(key),)
$(error Unable to fingerprint the ACT build configuration)
endif
out := $(abspath build/$(key))
deps := $(out)/source.d
mapped := $(out)/dflow/current/map
mapped_name := $(basename $(notdir $(source)))
map_outputs := $(addprefix $(mapped)/$(mapped_name),_chp.act _chplib.act .conf .stat)
map_input := $(mapped)/$(mapped_name)_chp.act
chp_input := $(if $(filter dataflow,$(FLOW)),$(map_input),$(source))
decomp := $(out)/decomp/current
ring := $(out)/ring/current
decomp_outputs := $(decomp)/design.act $(decomp)/expressions.act
ring_outputs := $(ring)/design.act $(ring)/expressions.act
ring_input := $(if $(filter decomp,$(SYNTH_MODE)),$(decomp)/design.act,$(chp_input))
prs_input := $(if $(filter prs,$(FLOW)),$(source),$(ring)/design.act)
design_products := $(if $(filter prs,$(FLOW)),$(deps),$(ring_outputs))

# adepend reports transitive imports. Empty rules let it rescan a removed import.
$(deps): $(source) Makefile config.mk $(ACT_CONFIGS) $(CONFIG_DEPS)
	@mkdir -p '$(@D)'; tmp=$$(mktemp '$@.XXXXXX'); \
	trap 'rm -f -- "$$tmp" "$$tmp.imports" "$$tmp.config"' EXIT; \
	ACT_PATH=$(call quote,$(project_path)) adepend $(act_flags) -Vconfig '$(source)' \
		>"$$tmp.imports" 2>"$$tmp.config" || { cat "$$tmp.config" >&2; exit 1; }; \
	{ sed '1s/^[^:]*://' "$$tmp.imports"; sed -n 's/^<actcore> Read configuration file: //p' "$$tmp.config"; } | \
		awk -v target='$@' '{ for (i = 1; i <= NF; i++) dep[$$i] = 1 } \
		END { printf "%s:", target; for (p in dep) printf " %s", p; \
		      print ""; for (p in dep) print p ":" }' >"$$tmp"; \
	mv -f -- "$$tmp" '$@'

ifneq ($(filter all test check dflow synth sim-prs netlist $(prs_goals) $(if $(filter dataflow,$(FLOW)),sim $(chp_goals)),$(or $(MAKECMDGOALS),all)),)
include $(deps)
endif

check: $(out)/checked.act
$(out)/checked.act: $(deps)
	@tmp=$$(mktemp '$@.XXXXXX'); trap 'rm -f -- "$$tmp"' EXIT; \
	ACT_PATH=$(call quote,$(project_path)) actflat $(act_flags) -p $(call quote,$(TOP)) '$(source)' >"$$tmp"; \
	mv -f -- "$$tmp" '$@'

# Publish all products together. Generated imports can keep using their
# original work directory even if another Make publishes a newer result.
stage = mkdir -p '$(1)'; work=$$(mktemp -d '$(1)/run.XXXXXX'); \
	trap 'rm -rf -- "$$work" "$$work.link"' EXIT; cd "$$work"
publish = ln -s "$$(basename -- "$$work")" "$$work.link"; mv -Tf -- "$$work.link" ../current; trap - EXIT
synth_config = mkdir cache; printf 'string synth.expropt.cache.local "%s/cache"\n' "$$work" > local.conf
map_path = $(if $(filter dataflow,$(FLOW)),$$(realpath '$(mapped)'):)

dflow: $(map_outputs)
# dflowmap derives its cache location from the input pathname.
$(map_outputs) &: $(deps)
	@$(call stage,$(out)/dflow); export ACT_PATH=$(call quote,$(project_path)); \
	ln -s $(call quote,$(source)) $(call quote,$(notdir $(source))); \
	dflowmap $(act_flags) $(DFLOW_FLAGS) -p $(call quote,$(TOP)) -o map $(call quote,$(notdir $(source))); \
	test -s 'map/$(mapped_name)_chp.act'; test -s 'map/$(mapped_name)_chplib.act'; \
	test -f 'map/$(mapped_name).conf'; test -f 'map/$(mapped_name).stat'; $(publish)

$(decomp_outputs) &: $(deps) $(if $(filter dataflow,$(FLOW)),$(map_outputs))
	@$(call stage,$(out)/decomp); export ACT_PATH="$(map_path)"$(call quote,$(project_path)); \
	$(synth_config); \
	synth2 $(act_flags) -cnf=local.conf -F decomp $(DECOMP_FLAGS) -p $(call quote,$(TOP)) \
		-e "$$work/expressions.act" -o design.act "$$(realpath '$(chp_input)')"; \
	test -s design.act; test -s expressions.act; $(publish)

synth: $(if $(filter prs,$(FLOW)),$(out)/prs-flat.act,$(design_products))
	@printf '%s\n' '$(prs_input)'
$(ring_outputs) &: $(deps) $(if $(filter decomp,$(SYNTH_MODE)),$(decomp_outputs),$(if $(filter dataflow,$(FLOW)),$(map_outputs)))
	@$(call stage,$(out)/ring); export ACT_PATH="$(map_path)"$(call quote,$(project_path)); \
	$(synth_config); \
	synth2 $(act_flags) -cnf=local.conf $(if $(filter decomp,$(SYNTH_MODE)),-ref=1) \
		-F ring -C $(call quote,$(CHANNEL)) $(SYNTH_FLAGS) -p $(call quote,$(if $(filter decomp,$(SYNTH_MODE)),$(DECOMP_TOP),$(TOP))) \
		-e "$$work/expressions.act" -o design.act "$$(realpath '$(ring_input)')"; \
	test -s design.act; test -s expressions.act; $(publish)

$(out)/prs-flat.act: $(design_products)
	@tmp=$$(mktemp '$@.XXXXXX'); trap 'rm -f -- "$$tmp"' EXIT; \
	ACT_PATH="$(map_path)"$(call quote,$(project_path)) actflat $(act_flags) -ref=$(PRS_REFINE) \
		-p $(call quote,$(PRS_TOP)) "$$(realpath '$(prs_input)')" >"$$tmp"; \
	grep -Eq '^[[:space:]]*prs([[:space:]<{]|$$)' "$$tmp" || { echo 'No PRS in the selected DUT and refinement' >&2; exit 1; }; \
	mv -f -- "$$tmp" '$@'

ifneq ($(prs_goals),)
$(prs_goals): $(out)/prs-flat.act
endif
ifneq ($(and $(chp_goals),$(filter dataflow,$(FLOW))),)
$(chp_goals): $(map_outputs)
endif

ifneq ($(test_goals),)
$(test_goals): test-%: tests/%.act
	@$(call stage,$(out)/tests/$*); \
	model=$(if $(filter $@,$(prs_goals)),prs,chp); input=$(call quote,$(abspath tests/$*.act)); top='$*'; \
	export ACT_PATH="$$work:$(map_path)"$(call quote,$(project_path)); \
	printf 'string level.default "%s"\n' "$$model" > sim.conf; \
	if test "$$model" = prs; then \
		printf 'import "%s";\n' "$$(realpath '$(prs_input)')" > actkit_dut.act; \
		harness='$*<>'; \
		if test -n '$(filter $*,$(PRS_TEMPLATE_TESTS))'; then \
			printf 'import "%s";\ndefproc actkit_test() { %s<@%s> bench; }\n' "$$input" '$*' $(call quote,$(PRS_TOP)) > top.act; \
			input=top.act; top=actkit_test; \
			harness=$(call quote,$*<@$(PRS_TOP)$(if $(findstring <,$(PRS_TOP)),,<>)>); \
		fi; \
		printf 'string_table level.types.chp "%s"\n' "$$harness" >> sim.conf; \
	fi; \
	{ if test -f '$(CURDIR)/tests/$*.sim'; then cat '$(CURDIR)/tests/$*.sim'; \
	  elif test "$$model" = prs; then printf '%s\n' 'mode reset' 'set Reset 1' cycle 'mode run' 'set Reset 0' cycle; \
	  else printf '%s\n' exit-on-warn cycle; fi; printf '\nquit\n'; } > commands; \
	status=0; timeout -k 2s $(call quote,$(SIM_TIMEOUT)) actsim $(act_flags) $(SIM_FLAGS) -Wlang_subst:on \
		$(if $(filter $@,$(prs_goals)),-ref=$(PRS_REFINE)) -cnf=sim.conf "$$input" "$$top" \
		< commands > sim.log 2>&1 || status=$$?; \
	cat sim.log; $(publish); \
	if test "$$status" -ne 0; then printf '%s: simulator status %s\n' '$*' "$$status" >&2; fi; \
	if test "$$status" -ne 0 || grep -Eq 'ASSERTION failed:|Execution aborted\.|substituting .* model|add-dflow-inst' sim.log \
		|| ! grep -Eq '^\[[[:space:]]*[0-9]+\][[:space:]]+<[^>]*>[[:space:]]+ACT_TEST_PASS[[:space:]]*$$' sim.log; then \
		echo '$*: FAIL (see build/$(key)/tests/$*/current/sim.log)' >&2; exit 1; \
	fi; printf '%s\n' '$*: PASS'
endif

ifneq ($(strip $(NETLIST_TECH)),)
netlist: $(out)/design.sp
	@printf '%s\n' '$<'
$(out)/design.sp: $(out)/prs-flat.act
	@tmp=$$(mktemp '$@.XXXXXX'); trap 'rm -f -- "$$tmp"' EXIT; \
	ACT_PATH="$(map_path)"$(call quote,$(project_path)) prs2net $(act_flags) -T$(call quote,$(NETLIST_TECH)) \
		-ref=$(PRS_REFINE) $(NETLIST_FLAGS) -p $(call quote,$(PRS_TOP)) -o "$$tmp" "$$(realpath '$(prs_input)')"; \
	grep -q '^\.subckt ' "$$tmp"; mv -f -- "$$tmp" '$@'
endif

endif
