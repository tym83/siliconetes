# Builds libboot.a: the Verilated boot sequencer (boot_ctrl with SIG=1: sha256_core + lms_verify) plus the harness.
VERILATOR ?= verilator
VROOT := $(shell $(VERILATOR) --getenv VERILATOR_ROOT)
RTL := ../../rtl/sha256/sha256_core.sv ../../rtl/lms/sha256_stream.sv ../../rtl/lms/lms_verify.sv ../../rtl/boot/boot_ctrl.sv
OBJ := obj_dir
SRAM_AW := 12
CXXFLAGS := -O2 -fPIC -std=c++17 -I$(OBJ) -I$(VROOT)/include -I$(VROOT)/include/vltstd -faligned-new -w -DBOOT_SRAM_AW=$(SRAM_AW)

all: libboot.a ../../pkg/boot/zz_libhash.go

$(OBJ)/Vboot_ctrl__ALL.a: $(RTL)
	$(VERILATOR) --cc --trace -O3 --x-assign fast --x-initial fast -Wno-fatal -Wno-lint -Wno-style \
	  -GSRAM_AW=$(SRAM_AW) -GSIG=1 -GTMR_W=40 -GTO_REPLAY=40\'d1099511627775 \
	  --prefix Vboot_ctrl --top-module boot_ctrl -Mdir $(OBJ) $(RTL)
	$(MAKE) -C $(OBJ) -f Vboot_ctrl.mk OPT_FAST="-O2 -fPIC" OPT_SLOW="-O1 -fPIC" CXXFLAGS="-fPIC" Vboot_ctrl__ALL.a

boot.o: boot.cpp boot.h $(OBJ)/Vboot_ctrl__ALL.a
	$(CXX) $(CXXFLAGS) -c boot.cpp -o $@

# verilated runtime objects come from libchip.a (emu/chip), linked alongside
libboot.a: boot.o $(OBJ)/Vboot_ctrl__ALL.a
	cp $(OBJ)/Vboot_ctrl__ALL.a $@
	ar rcs $@ boot.o

.PHONY: all

# Go's build cache does not track static libraries named in cgo LDFLAGS; a generated constant
# with their digest makes the package hash change whenever the Verilated model changes.
../../pkg/boot/zz_libhash.go: libboot.a
	sh ../libhash.sh boot $@ libboot.a
