#!/bin/sh
# usage: export_board.sh <board>  (inside the KiCad container) - ERC, DRC and fabrication outputs
B=$1
cd /work/hw/$B || exit 1
mkdir -p fab render docs
kicad-cli sch erc --severity-all -o erc.rpt $B.kicad_sch | tail -1
kicad-cli sch erc --severity-all --format json -o erc.json $B.kicad_sch >/dev/null
kicad-cli pcb drc --severity-all --schematic-parity -o drc.rpt $B.kicad_pcb | tail -1
kicad-cli pcb drc --severity-all --schematic-parity --format json -o drc.json $B.kicad_pcb >/dev/null
rm -rf fab/gerbers && mkdir -p fab/gerbers
kicad-cli pcb export gerbers -o fab/gerbers/ -l "F.Cu,In1.Cu,In2.Cu,In3.Cu,In4.Cu,B.Cu,F.Paste,B.Paste,F.Silkscreen,B.Silkscreen,F.Mask,B.Mask,Edge.Cuts" $B.kicad_pcb >/dev/null
kicad-cli pcb export drill -o fab/gerbers/ --format excellon --excellon-separate-th --generate-map --map-format gerberx2 $B.kicad_pcb >/dev/null
kicad-cli pcb export pos -o fab/$B-pos.csv --format csv --units mm --side both --exclude-dnp $B.kicad_pcb >/dev/null
kicad-cli sch export bom -o fab/$B-bom-kicad.csv --fields 'Reference,Value,Footprint,${QUANTITY},MPN,Manufacturer,LCSC,DigiKey,Assembly,Note' \
  --labels 'Reference,Value,Footprint,Qty,MPN,Manufacturer,LCSC,DigiKey,Assembly,Note' --group-by 'Value,Footprint,MPN,LCSC' --exclude-dnp $B.kicad_sch >/dev/null
kicad-cli sch export pdf -o docs/$B-schematic.pdf $B.kicad_sch >/dev/null
kicad-cli pcb export pdf -o docs/$B-assembly-top.pdf -l "F.Fab,Edge.Cuts" --mode-single $B.kicad_pcb >/dev/null 2>&1 || kicad-cli pcb export pdf -o docs/$B-assembly-top.pdf -l "F.Fab,Edge.Cuts" $B.kicad_pcb >/dev/null
kicad-cli pcb export pdf -o docs/$B-assembly-bottom.pdf -l "B.Fab,Edge.Cuts" --mirror $B.kicad_pcb >/dev/null 2>&1
kicad-cli pcb render --side top --width 1800 --height 1400 --quality high --background opaque -o render/$B-top.png $B.kicad_pcb >/dev/null 2>&1
kicad-cli pcb render --side bottom --width 1800 --height 1400 --quality high --background opaque -o render/$B-bottom.png $B.kicad_pcb >/dev/null 2>&1
kicad-cli pcb render --side top --rotate "-40,0,-30" --perspective --zoom 0.9 --width 1800 --height 1400 --quality high --background opaque -o render/$B-iso.png $B.kicad_pcb >/dev/null 2>&1
(cd fab && rm -f $B-gerbers.zip && python3 -c "
import zipfile,os
z=zipfile.ZipFile('$B-gerbers.zip','w',zipfile.ZIP_DEFLATED)
[z.write(os.path.join('gerbers',f),f) for f in sorted(os.listdir('gerbers'))]")
ls fab fab/gerbers render docs | tr '\n' ' '; echo
