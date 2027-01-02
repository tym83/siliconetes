/* kube-silicon boot ROM: code and read-only data in ROM, data, bss and stack in on-chip SRAM. */
OUTPUT_ARCH(riscv)
ENTRY(_start)
MEMORY {
  ROM  (rx)  : ORIGIN = 0x00010000, LENGTH = 64K
  SRAM (rwx) : ORIGIN = 0x08000000, LENGTH = 256K
}
SECTIONS {
  .text : { KEEP(*(.text.start)) *(.text .text.*) } > ROM
  .rodata : { *(.rodata .rodata.* .srodata .srodata.*) } > ROM
  .data : { _data = .; *(.data .data.* .sdata .sdata.*) . = ALIGN(4); _edata = .; } > SRAM AT > ROM
  _data_lma = LOADADDR(.data);
  .bss (NOLOAD) : { _bss = .; *(.bss .bss.* .sbss .sbss.* COMMON) . = ALIGN(4); _ebss = .; } > SRAM
  _stack_top = ORIGIN(SRAM) + LENGTH(SRAM);
  /DISCARD/ : { *(.comment) *(.riscv.attributes) *(.note*) }
}
