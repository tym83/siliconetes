# Builds libnetcard.a: the Verilated cluster network card (rtl/netcard) plus the harness.
# The emulator widens the tables beyond the sky130 defaults of the RTL.
VERILATOR ?= verilator
VROOT := $(shell $(VERILATOR) --getenv VERILATOR_ROOT)
RTL := ../../rtl/netcard/netcard.sv ../../rtl/netcard/netcard_lb.sv ../../rtl/netcard/netcard_policy.sv
OBJ := obj_dir
# services, endpoints per service, Maglev slots, affinity entries, identity entries, rules, flow-log depth
S := 128
E := 8
M := 64
A := 64
I := 512
R := 1024
FL := 64
PAW := 13
CAW := 12
PARAMS := -GS=$(S) -GE=$(E) -GM=$(M) -GA=$(A) -GI=$(I) -GR=$(R) -GFL=$(FL) -GPAW=$(PAW) -GCAW=$(CAW)
DEFS := -DNC_S=$(S) -DNC_E=$(E) -DNC_M=$(M) -DNC_A=$(A) -DNC_I=$(I) -DNC_R=$(R) -DNC_FL=$(FL) -DNC_PAW=$(PAW) -DNC_CAW=$(CAW)
CXXFLAGS := -O2 -fPIC -std=c++17 -I$(OBJ) -I$(VROOT)/include -I$(VROOT)/include/vltstd -faligned-new -w

all: libnetcard.a ../../pkg/netcard/zz_libhash.go

$(OBJ)/Vnetcard__ALL.a: $(RTL) Makefile
	$(VERILATOR) --cc -O3 --x-assign fast --x-initial fast -Wno-fatal -Wno-lint -Wno-style \
	  --unroll-count 8192 --unroll-stmts 100000 $(PARAMS) --top-module netcard -Mdir $(OBJ) $(RTL)
	$(MAKE) -C $(OBJ) -f Vnetcard.mk OPT_FAST="-O2 -fPIC" OPT_SLOW="-O1 -fPIC" CXXFLAGS="-fPIC" Vnetcard__ALL.a

verilated.o: $(VROOT)/include/verilated.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
verilated_threads.o: $(VROOT)/include/verilated_threads.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
netcard.o: netcard.cpp netcard.h $(OBJ)/Vnetcard__ALL.a
	$(CXX) $(CXXFLAGS) $(DEFS) -c netcard.cpp -o $@

libnetcard.a: netcard.o verilated.o verilated_threads.o $(OBJ)/Vnetcard__ALL.a
	cp $(OBJ)/Vnetcard__ALL.a $@
	ar rcs $@ netcard.o verilated.o verilated_threads.o

# Go's build cache does not track static libraries named in cgo LDFLAGS; a generated constant
# with their digest makes the package hash change whenever the Verilated model changes.
../../pkg/netcard/zz_libhash.go: libnetcard.a
	sh ../libhash.sh netcard $@ libnetcard.a

.PHONY: all
