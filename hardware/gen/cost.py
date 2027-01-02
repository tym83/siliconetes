"""Per-board BOM files (full BOM with stock, JLCPCB BOM) and a cost estimate from the logged stock check."""
import csv, json, os, sys, collections
import boards

stock = json.load(open(sys.argv[1]))
outdir = sys.argv[2]
N = int(sys.argv[3]) if len(sys.argv) > 3 else 1   # boards built
summary = {}


def unit_price(code, qty):
    p = stock['parts'].get(code, {})
    best = None
    for ladder, price in p.get('prices') or []:
        if price is None:
            continue
        lo = ladder if isinstance(ladder, int) else int(str(ladder).split('-')[0].replace('+', '') or 1)
        if qty >= lo or best is None:
            best = price
    if best is None and p.get('jlc', {}).get('price'):
        best = p['jlc']['price']
    return best


for name, fn in boards.ALL.items():
    bd = fn()
    groups = collections.OrderedDict()
    for p in bd.parts:
        if p.fields.get('Assembly') == '-':
            continue
        k = (p.value, p.fp, p.fields.get('MPN', ''), p.fields.get('LCSC', ''))
        groups.setdefault(k, []).append(p)
    rows, total, spend, missing = [], 0.0, 0.0, []
    for (val, fp, mpn, code), ps in groups.items():
        qty = len(ps)
        st = stock['parts'].get(code, {})
        buy = max(qty * N, st.get('min_buy') or 1)
        up = unit_price(code, buy) if code else None
        line = (up or 0) * qty
        total += line
        spend += (up or 0) * buy
        if up is None:
            missing.append(mpn)
        real_mpn = st.get('mpn') or mpn
        rows.append(dict(Designator=','.join(p.ref for p in ps), Qty=qty, Value=val, Footprint=fp.split(':')[1],
                         MPN=real_mpn, Manufacturer=st.get('brand') or ps[0].fields.get('Manufacturer', ''),
                         LCSC=code, DigiKey=ps[0].fields.get('DigiKey', ''),
                         LCSC_stock=st.get('stock', ''), JLC_stock=st.get('jlc', {}).get('stock', ''),
                         Unit_USD=('%.4f' % up) if up is not None else '', Line_USD='%.2f' % line, Min_order=buy,
                         Assembly=ps[0].fields.get('Assembly', ''), Note=ps[0].fields.get('Note', '')))
    d = os.path.join(outdir, name, 'fab')
    os.makedirs(d, exist_ok=True)
    with open(os.path.join(d, name + '-bom.csv'), 'w', newline='') as f:
        w = csv.DictWriter(f, fieldnames=list(rows[0].keys()))
        w.writeheader(); w.writerows(rows)
    with open(os.path.join(d, name + '-bom-jlcpcb.csv'), 'w', newline='') as f:
        w = csv.writer(f)
        w.writerow(['Comment', 'Designator', 'Footprint', 'LCSC Part #'])
        for r in rows:
            w.writerow([r['Value'], r['Designator'], r['Footprint'], r['LCSC']])
    fpga = [r for r in rows if 'LFE5' in r['MPN']]
    summary[name] = dict(parts=sum(r['Qty'] for r in rows), lines=len(rows), total_usd=round(total, 2), spend_at_min_order_usd=round(spend, 2),
                         fpga_usd=float(fpga[0]['Line_USD']) if fpga else 0, no_price=missing,
                         out_of_stock_lcsc=[r['MPN'] for r in rows if r['LCSC'] and r['LCSC_stock'] in (0, '0')],
                         out_of_stock_lcsc_and_jlc=[r['MPN'] for r in rows if r['LCSC'] and r['LCSC_stock'] in (0, '0') and r['JLC_stock'] in (0, '0', '')])
json.dump(dict(checked_utc=stock['checked_utc'], boards_built=N, boards=summary), open(os.path.join(outdir, 'cost.json'), 'w'), indent=1)
for k, v in summary.items():
    print(k, v)
