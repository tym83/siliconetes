# Builds libpgcard.a: the Verilated PostgreSQL card datapath (page buffer, scan_filter, mvcc_vis, crc32c) plus the harness.
VERILATOR ?= verilator
VROOT := $(shell $(VERILATOR) --getenv VERILATOR_ROOT)
RTL := pgcard_top.sv ../../rtl/pgcard/mvcc_vis.sv ../../rtl/pgcard/scan_filter.sv ../../rtl/pgcard/crc32c.sv
OBJ := obj_dir
CXXFLAGS := -O2 -fPIC -std=c++17 -I$(OBJ) -I$(VROOT)/include -I$(VROOT)/include/vltstd -faligned-new -w

all: libpgcard.a

$(OBJ)/Vpgcard_top__ALL.a: $(RTL)
	$(VERILATOR) --cc -O3 --x-assign fast --x-initial fast -Wno-fatal -Wno-lint -Wno-style \
	  --top-module pgcard_top -Mdir $(OBJ) $(RTL)
	$(MAKE) -C $(OBJ) -f Vpgcard_top.mk OPT_FAST="-O2 -fPIC" OPT_SLOW="-O1 -fPIC" CXXFLAGS="-fPIC" Vpgcard_top__ALL.a

verilated.o: $(VROOT)/include/verilated.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
verilated_threads.o: $(VROOT)/include/verilated_threads.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
pgcard.o: pgcard.cpp pgcard.h $(OBJ)/Vpgcard_top__ALL.a
	$(CXX) $(CXXFLAGS) -c pgcard.cpp -o $@

libpgcard.a: pgcard.o verilated.o verilated_threads.o $(OBJ)/Vpgcard_top__ALL.a
	cp $(OBJ)/Vpgcard_top__ALL.a $@
	ar rcs $@ pgcard.o verilated.o verilated_threads.o

lint:
	$(VERILATOR) --lint-only -Wall --top-module pgcard_top $(RTL)

.PHONY: all lint
