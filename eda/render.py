# KLayout batch render of a GDS: klayout -b -r render.py -rd gds=<file> -rd out=<prefix> -rd lyp=<layer props>
# Writes <prefix>_layout.png (whole die, all layers) and <prefix>_detail.png (about 50 µm around the centre of the die).
import pya

view = pya.LayoutView()
view.set_config("background-color", "#000000")
view.set_config("grid-visible", "false")
view.set_config("text-visible", "false")
cv = view.load_layout(gds, 0)
view.load_layer_props(lyp)
view.max_hier()
view.zoom_fit()
view.save_image_with_options(out + "_layout.png", 2400, 2400, 0, 0, 0, pya.DBox(), False)
box = view.cellview(cv).cell.dbbox()
w = min(box.width() * 0.03, 25.0)   # about 50 um across: single cells and wires are visible
c = box.center()
view.zoom_box(pya.DBox(c.x - w, c.y - w, c.x + w, c.y + w))
view.save_image_with_options(out + "_detail.png", 2400, 2400, 0, 0, 0, pya.DBox(), False)
print("rendered", out)
