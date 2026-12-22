"""Собирает docs/admin.gif и docs/bot.gif из кадров record.mjs: подпись снизу, общая палитра."""
import json
import sys
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

src = Path(sys.argv[1])
docs = Path(__file__).resolve().parent.parent
BAR = 52


def font(size):
    for name in ("segoeuib.ttf", "DejaVuSans-Bold.ttf", "Arial Bold.ttf"):
        try:
            return ImageFont.truetype(name, size)
        except OSError:
            pass
    sys.exit("не нашёл шрифт с кириллицей")


for kind, frames in json.loads((src / "frames.json").read_text("utf-8")).items():
    images = []
    for f in frames:
        shot = Image.open(src / f["file"]).convert("RGB")
        im = Image.new("RGB", (shot.width, shot.height + BAR), "#e3120b")
        im.paste(shot, (0, 0))
        size = 22
        while font(size).getlength(f["caption"]) > shot.width - 32:
            size -= 1
        ImageDraw.Draw(im).text((shot.width / 2, shot.height + BAR / 2), f["caption"], font=font(size), fill="white", anchor="mm")
        images.append(im)
    # одна палитра на все кадры, иначе цвета мигают
    sheet = Image.new("RGB", (images[0].width, images[0].height * len(images)))
    for i, im in enumerate(images):
        sheet.paste(im, (0, i * im.height))
    pal = sheet.quantize(96, method=Image.Quantize.MEDIANCUT)
    out = [im.quantize(palette=pal, dither=Image.Dither.NONE) for im in images]
    path = docs / f"{kind}.gif"
    out[0].save(path, save_all=True, append_images=out[1:], duration=[f["ms"] for f in frames], loop=0, optimize=True)
    print(path.name, f"{path.stat().st_size / 1024:.0f} КБ, {len(out)} кадров, {sum(f['ms'] for f in frames) / 1000:.0f} с")
