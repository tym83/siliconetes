# Builds libgitops.a: Verilated sha1_core, yaml_lexer and reconciler plus the harness.
VERILATOR ?= verilator
VROOT := $(shell $(VERILATOR) --getenv VERILATOR_ROOT)
N := 64
VFLAGS := --cc -O3 --x-assign fast --x-initial fast -Wno-fatal -Wno-lint -Wno-style
CXXFLAGS := -O2 -fPIC -std=c++17 -Isha1 -Iyaml -Irecon -I$(VROOT)/include -I$(VROOT)/include/vltstd -faligned-new -w -DRECON_N=$(N)
VMK := OPT_FAST="-O2 -fPIC" OPT_SLOW="-O1 -fPIC" CXXFLAGS="-fPIC"

all: libgitops.a ../../pkg/gitops/zz_libhash.go

sha1/Vsha1_core__ALL.a: ../../rtl/sha1/sha1_core.sv
	$(VERILATOR) $(VFLAGS) --top-module sha1_core -Mdir sha1 $<
	$(MAKE) -C sha1 -f Vsha1_core.mk $(VMK) Vsha1_core__ALL.a
yaml/Vyaml_lexer__ALL.a: ../../rtl/yaml/yaml_lexer.sv
	$(VERILATOR) $(VFLAGS) --top-module yaml_lexer -Mdir yaml $<
	$(MAKE) -C yaml -f Vyaml_lexer.mk $(VMK) Vyaml_lexer__ALL.a
recon/Vreconciler__ALL.a: ../../rtl/recon/reconciler.sv
	$(VERILATOR) $(VFLAGS) -GN=$(N) --top-module reconciler -Mdir recon $<
	$(MAKE) -C recon -f Vreconciler.mk $(VMK) Vreconciler__ALL.a

gitops.o: gitops.cpp gitops.h sha1/Vsha1_core__ALL.a yaml/Vyaml_lexer__ALL.a recon/Vreconciler__ALL.a
	$(CXX) $(CXXFLAGS) -c gitops.cpp -o $@

# The three model archives are linked side by side (see pkg/gitops); the verilated runtime
# objects come from libchip.a (emu/chip).
libgitops.a: gitops.o
	ar rcs $@ gitops.o

.PHONY: all

# Go's build cache does not track static libraries named in cgo LDFLAGS; a generated constant
# with their digest makes the package hash change whenever the Verilated model changes.
../../pkg/gitops/zz_libhash.go: libgitops.a sha1/Vsha1_core__ALL.a yaml/Vyaml_lexer__ALL.a recon/Vreconciler__ALL.a
	sh ../libhash.sh gitops $@ libgitops.a sha1/Vsha1_core__ALL.a yaml/Vyaml_lexer__ALL.a recon/Vreconciler__ALL.a
