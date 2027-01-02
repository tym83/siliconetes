"""KiCad position file -> JLCPCB CPL (Designator, Mid X, Mid Y, Layer, Rotation)."""
import csv, sys
src, dst = sys.argv[1], sys.argv[2]
with open(src) as f, open(dst, 'w', newline='') as g:
    w = csv.writer(g)
    w.writerow(['Designator', 'Mid X', 'Mid Y', 'Layer', 'Rotation'])
    for r in csv.DictReader(f):
        w.writerow([r['Ref'], r['PosX'] + 'mm', r['PosY'] + 'mm', 'Top' if r['Side'] == 'top' else 'Bottom', r['Rot']])
