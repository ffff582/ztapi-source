"""Rasterize a fixed Chinese config label using the verified test-only WQY face."""
import ctypes as c
import hashlib
import json
from pathlib import Path
import sys


def main(root, error_503=False):
    directory = root / "checks"
    font = directory / "wqy-zenhei.ttc"
    expected = json.loads((root / "provenance/manifest.json").read_text())["test_font_sha256"]
    if hashlib.sha256(font.read_bytes()).hexdigest() != expected:
        raise ValueError("font digest mismatch")
    ft, cairo = c.CDLL("libfreetype.so.6"), c.CDLL("libcairo.so.2")
    ptr, integer, dbl = c.c_void_p, c.c_int, c.c_double
    def fn(lib, name, result, *args):
        f = getattr(lib, name)
        f.restype, f.argtypes = result, args
        return f
    library, ft_face = ptr(), ptr()
    init = fn(ft,"FT_Init_FreeType",integer,c.POINTER(ptr))
    face = fn(ft,"FT_New_Face",integer,ptr,c.c_char_p,c.c_long,c.POINTER(ptr))
    if init(c.byref(library)) or face(library,bytes(font),0,c.byref(ft_face)):
        raise ValueError("FreeType could not load signed TTC")
    cface = fn(cairo,"cairo_ft_font_face_create_for_ft_face",ptr,ptr,integer)(ft_face,0)
    surface = fn(cairo,"cairo_image_surface_create",ptr,integer,integer,integer)(1,400,120)
    ctx = fn(cairo,"cairo_create",ptr,ptr)(surface)
    rgb = fn(cairo,"cairo_set_source_rgb",None,ptr,dbl,dbl,dbl)
    rgb(ctx,1,1,1)
    fn(cairo,"cairo_paint",None,ptr)(ctx)
    rgb(ctx,0,0,0)
    fn(cairo,"cairo_set_font_face",None,ptr,ptr)(ctx,cface)
    fn(cairo,"cairo_set_font_size",None,ptr,dbl)(ctx,44)
    fn(cairo,"cairo_move_to",None,ptr,dbl,dbl)(ctx,36,75)
    fn(cairo,"cairo_show_text",None,ptr,c.c_char_p)(ctx,("ERROR 503" if error_503 else "模型配置").encode())
    if fn(cairo,"cairo_status",integer,ptr)(ctx):
        raise ValueError("fixture rendering failed")
    dest = directory / ("error-503.png" if error_503 else "config-cn.png")
    if dest.exists() or fn(cairo,"cairo_surface_write_to_png",integer,ptr,c.c_char_p)(surface,bytes(dest)):
        raise ValueError("fixture publication failed")
    print("synthetic "+dest.name+" sha256=" + hashlib.sha256(dest.read_bytes()).hexdigest())


if __name__ == "__main__":
    main(Path(sys.argv[1]),sys.argv[2:]==["--error-503"])
