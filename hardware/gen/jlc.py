"""Query the JLCPCB/LCSC public parts search and product endpoints; prints stock and unit price."""
import json, sys, urllib.request

UA = {'User-Agent': 'Mozilla/5.0', 'Content-Type': 'application/json'}


def search(kw, n=8):
    req = urllib.request.Request(
        'https://jlcpcb.com/api/overseas-pcb-order/v1/shoppingCart/smtGood/selectSmtComponentList',
        data=json.dumps({'keyword': kw, 'currentPage': 1, 'pageSize': n}).encode(), headers=UA)
    d = json.load(urllib.request.urlopen(req, timeout=30))
    out = []
    for c in (d.get('data') or {}).get('componentPageInfo', {}).get('list', []) or []:
        p = c.get('componentPrices') or [{}]
        out.append(dict(lcsc=c['componentCode'], mpn=c['componentModelEn'], brand=c['componentBrandEn'],
                        stock=c['stockCount'], price=p[0].get('productPrice'), lib=c['componentLibraryType'],
                        pkg=c.get('componentSpecificationEn'), note=c.get('noBuyReason')))
    return out


def lcsc(code):
    req = urllib.request.Request('https://wmsc.lcsc.com/ftps/wm/product/detail?productCode=' + code,
                                 headers={'User-Agent': 'Mozilla/5.0'})
    r = json.load(urllib.request.urlopen(req, timeout=30))['result']
    pr = r.get('productPriceList') or [{}]
    return dict(lcsc=code, mpn=r['productModel'], brand=r['brandNameEn'], stock=r['stockNumber'],
                price=pr[0].get('usdPrice', pr[0].get('productPrice')), pkg=r.get('encapStandard'))


if __name__ == '__main__':
    for kw in sys.argv[1:]:
        if kw.startswith('C') and kw[1:].isdigit():
            print(lcsc(kw))
        else:
            for r in search(kw):
                print(kw, '|', r)
