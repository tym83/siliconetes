# Builds libdev.a: the Verilated expansion slot (xbus + gpu_card + evt_fabric) plus the harness.
VERILATOR ?= verilator
VROOT := $(shell $(VERILATOR) --getenv VERILATOR_ROOT)
RTL := devslot_top.sv ../../rtl/xbus/xbus_ltssm.sv ../../rtl/xbus/devdisc.sv ../../rtl/xbus/xbus.sv \
       ../../rtl/gpu/gpu_card.sv ../../rtl/evt/evt_fabric.sv
OBJ := obj_dir
CXXFLAGS := -O2 -fPIC -std=c++17 -I$(OBJ) -I$(VROOT)/include -I$(VROOT)/include/vltstd -faligned-new -w

all: libdev.a

$(OBJ)/Vdevslot_top__ALL.a: $(RTL)
	$(VERILATOR) --cc -O3 --x-assign fast --x-initial fast -Wno-fatal -Wno-lint -Wno-style \
	  --top-module devslot_top -Mdir $(OBJ) $(RTL)
	$(MAKE) -C $(OBJ) -f Vdevslot_top.mk OPT_FAST="-O2 -fPIC" OPT_SLOW="-O1 -fPIC" CXXFLAGS="-fPIC" Vdevslot_top__ALL.a

verilated.o: $(VROOT)/include/verilated.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
verilated_threads.o: $(VROOT)/include/verilated_threads.cpp
	$(CXX) $(CXXFLAGS) -c $< -o $@
dev.o: dev.cpp dev.h $(OBJ)/Vdevslot_top__ALL.a
	$(CXX) $(CXXFLAGS) -c dev.cpp -o $@

libdev.a: dev.o verilated.o verilated_threads.o $(OBJ)/Vdevslot_top__ALL.a
	cp $(OBJ)/Vdevslot_top__ALL.a $@
	ar rcs $@ dev.o verilated.o verilated_threads.o

lint:
	$(VERILATOR) --lint-only -Wall --top-module devslot_top $(RTL)

.PHONY: all lint
