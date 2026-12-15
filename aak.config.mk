# Project entry point. FLOW may be chp, dataflow (mapped to CHP), or prs.
SOURCE ?= src/main.act
TOP ?= main
FLOW ?= chp

# Direct ring synthesis or decomposition followed by ring synthesis.
SYNTH_MODE ?= ring
CHANNEL ?= bd
SYNTH_FLAGS ?= -E abc
DECOMP_FLAGS ?= -O
# For qualified or specialized process names, set the generated names explicitly.
DECOMP_TOP ?= decomp_$(TOP)
PRS_TOP ?= $(if $(filter prs,$(FLOW)),$(TOP),ring_$(if $(filter decomp,$(SYNTH_MODE)),$(DECOMP_TOP),$(TOP)))
PRS_REFINE ?= $(if $(filter prs,$(FLOW)),0,$(if $(filter decomp,$(SYNTH_MODE)),2,1))

# ACT_CONFIGS lists project .conf files in include order.
# List nested includes and other build inputs in CONFIG_DEPS. Use absolute paths inside .conf includes.
ACT_CONFIGS ?=
CONFIG_DEPS ?=
ACT_FLAGS ?=
DFLOW_FLAGS ?=
SIM_FLAGS ?=
SIM_TIMEOUT ?= 30s
# tests/*_test.act use the filename stem as their top and log("ACT_TEST_PASS").
# *_prs_test.act can import the lowered design through "aak_dut.act".
# List PRS tests that take the actual DUT as an ACT ptype template argument.
# A matching tests/<name>.sim can supply native actsim commands.
PRS_TEMPLATE_TESTS ?= main_prs_test
SIM_TEST ?= main_test
PRS_TEST ?= main_prs_test

# Required for netlist. Use an ACT technology name or an absolute configuration directory.
NETLIST_TECH ?=
NETLIST_FLAGS ?=
