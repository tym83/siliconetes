# Builds libkvcard.a: the Verilated Valkey card datapath (kv_probe with its SRAMs, crc16_slot) plus the harness.
VERILATOR ?= verilator
VROOT := $(shell $(VERILATOR) --getenv VERILATOR_ROOT)
RTL := kvcard_top.sv ../../rtl/kvcard/kv_probe.sv ../../rtl/kvcard/crc16_slot.sv
OBJ := obj_dir
CXXFLAGS := -O2 -fPIC -std=c++17 -I$(OBJ) -I$(VROOT)/include -I$(VROOT)/include/vltstd -faligned-new -w

all: libkvcard.a ../../pkg/kvcard/zz_libhash.go

$(OBJ)/Vkvcard_top__ALL.a: $(RTL)
	$(VERILATOR) --cc -O3 --x-assign fast --x-initial fast -Wno-fatal -Wno-lint -Wno-style \
	  --top-module kvcard_top -Mdir $(OBJ) $(RTL)
	$(MAKE) -C $(OBJ) -f Vkvcard_top.mk OPT_FAST="-O2 -fPIC" OPT_SLOW="-O1 -fPIC" CXXFLAGS="-fPIC" Vkvcard_top__ALL.a

verilated.o: $(VROOT)/include/verilated.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
verilated_threads.o: $(VROOT)/include/verilated_threads.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
kvcard.o: kvcard.cpp kvcard.h $(OBJ)/Vkvcard_top__ALL.a
	$(CXX) $(CXXFLAGS) -c kvcard.cpp -o $@

libkvcard.a: kvcard.o verilated.o verilated_threads.o $(OBJ)/Vkvcard_top__ALL.a
	cp $(OBJ)/Vkvcard_top__ALL.a $@
	ar rcs $@ kvcard.o verilated.o verilated_threads.o

../../pkg/kvcard/zz_libhash.go: libkvcard.a
	sh ../libhash.sh kvcard $@ libkvcard.a

lint:
	$(VERILATOR) --lint-only -Wall --top-module kvcard_top $(RTL)

.PHONY: all lint
