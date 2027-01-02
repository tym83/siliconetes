# Builds libchip.a: the Verilated object store engine plus the harness.
VERILATOR ?= verilator
VROOT := $(shell $(VERILATOR) --getenv VERILATOR_ROOT)
RTL := ../../rtl/ose/ose_top.sv
OBJ := obj_dir
CXXFLAGS := -O2 -fPIC -std=c++17 -I$(OBJ) -I$(VROOT)/include -I$(VROOT)/include/vltstd -faligned-new -w

all: libchip.a ../../pkg/chip/zz_libhash.go

$(OBJ)/Vose_top__ALL.a: $(RTL)
	$(VERILATOR) --cc --trace -O3 --x-assign fast --x-initial fast -GNSUB=256 -GKEYW=64 \
	  --top-module ose_top -Mdir $(OBJ) $(RTL)
	$(MAKE) -C $(OBJ) -f Vose_top.mk OPT_FAST="-O2 -fPIC" OPT_SLOW="-O1 -fPIC" CXXFLAGS="-fPIC" Vose_top__ALL.a

verilated.o: $(VROOT)/include/verilated.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
verilated_vcd_c.o: $(VROOT)/include/verilated_vcd_c.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
verilated_threads.o: $(VROOT)/include/verilated_threads.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
chip.o: chip.cpp chip.h $(OBJ)/Vose_top__ALL.a
	$(CXX) $(CXXFLAGS) -c chip.cpp -o $@

libchip.a: chip.o verilated.o verilated_vcd_c.o verilated_threads.o $(OBJ)/Vose_top__ALL.a
	cp $(OBJ)/Vose_top__ALL.a $@
	ar rcs $@ chip.o verilated.o verilated_vcd_c.o verilated_threads.o

clean-build:
	@echo "remove obj_dir and *.o/*.a by hand if needed"
.PHONY: all clean-build

# Go's build cache does not track static libraries named in cgo LDFLAGS; a generated constant
# with their digest makes the package hash change whenever the Verilated model changes.
../../pkg/chip/zz_libhash.go: libchip.a
	sh ../libhash.sh chip $@ libchip.a
