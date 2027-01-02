"""Stock and price check of every LCSC part number used on the boards, from the public LCSC product record.
Writes a JSON log with the UTC time of the check."""
import json, sys, time, datetime, urllib.request
import boards, jlc

out = sys.argv[1]
codes = {}
for name, fn in boards.ALL.items():
    for p in fn().parts:
        c = p.fields.get('LCSC')
        if c:
            codes.setdefault(c, {'mpn_expected': p.fields.get('MPN'), 'value': p.value, 'boards': set()})['boards'].add(name)
res = {'checked_utc': datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ'),
       'source': 'https://wmsc.lcsc.com/ftps/wm/product/detail?productCode=<code> (public LCSC product record)',
       'parts': {}}
for c, info in sorted(codes.items()):
    try:
        r = json.load(urllib.request.urlopen(urllib.request.Request(
            'https://wmsc.lcsc.com/ftps/wm/product/detail?productCode=' + c, headers={'User-Agent': 'Mozilla/5.0'}), timeout=30))['result']
        prices = [(x.get('ladder'), x.get('usdPrice', x.get('productPrice'))) for x in (r.get('productPriceList') or [])]
        res['parts'][c] = dict(mpn=r['productModel'], brand=r['brandNameEn'], desc=r.get('productIntroEn'),
                               package=r.get('encapStandard'), stock=r['stockNumber'], prices=prices,
                               min_buy=r.get('minBuyNumber'), mpn_expected=info['mpn_expected'],
                               boards=sorted(info['boards']))
    except Exception as e:
        res['parts'][c] = dict(error='LCSC record: ' + str(e), mpn_expected=info['mpn_expected'], boards=sorted(info['boards']))
    try:
        j = [x for x in jlc.search(c, 3) if x['lcsc'] == c]
        if j:
            res['parts'][c]['jlc'] = dict(mpn=j[0]['mpn'], stock=j[0]['stock'], price=j[0]['price'], library=j[0]['lib'])
    except Exception as e:
        res['parts'][c]['jlc'] = dict(error=str(e))
    time.sleep(0.3)
json.dump(res, open(out, 'w'), indent=1)
for c, v in res['parts'].items():
    print(c, v.get('mpn'), '| exp', v.get('mpn_expected'), '| lcsc', v.get('stock'), '| jlc', v.get('jlc', {}).get('stock'),
          '| price', (v.get('prices') or [[0, 0]])[0][1])
