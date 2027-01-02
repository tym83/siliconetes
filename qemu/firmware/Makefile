# Builds the kube-silicon boot ROM: bare-metal RV32IMAC, no libc, no operating system.
CROSS ?= riscv64-unknown-elf-
CC := $(CROSS)gcc
OBJCOPY := $(CROSS)objcopy
CFLAGS := -march=rv32imac_zicsr -mabi=ilp32 -Os -g -ffreestanding -fno-builtin -nostdlib -Wall -Wextra \
          -mcmodel=medlow -fno-pic
OBJS := start.o main.o io.o pcie.o irq.o

all: firmware.bin

%.o: %.c ks.h
	$(CC) $(CFLAGS) -c $< -o $@
%.o: %.S
	$(CC) $(CFLAGS) -c $< -o $@

firmware.elf: $(OBJS) link.ld
	$(CC) $(CFLAGS) -T link.ld -o $@ $(OBJS) -lgcc

firmware.bin: firmware.elf
	$(OBJCOPY) -O binary $< $@
	@ls -l $@

.PHONY: all
