"""Собирает анимации README (docs/*.webp) из снимков record.mjs: окно на спокойном фоне, курсор, прокрутка, переходы.

    python docs/demo/render.py <папка> [admin site bot]
"""
import json
import sys
from concurrent.futures import ProcessPoolExecutor
from functools import lru_cache
from pathlib import Path

from PIL import Image, ImageChops, ImageDraw, ImageFilter, ImageFont

DOCS = Path(__file__).resolve().parent.parent
BG, INK, PAGE = (219, 230, 235), (24, 38, 46), (16, 25, 30)
PAD, CAP, RADIUS = 36, 76, 12
STEP = 40  # мс на кадр в движении, 25 кадров в секунду


@lru_cache(None)
def font(size):
    for name in ("seguisb.ttf", "segoeuib.ttf", "DejaVuSans-Bold.ttf", "Arial Bold.ttf"):
        try:
            return ImageFont.truetype(name, size)
        except OSError:
            pass
    sys.exit("не нашёл шрифт с кириллицей")


def ease(t):
    return 4 * t**3 if t < 0.5 else 1 - (2 - 2 * t) ** 3 / 2


def steps(ms):
    n = max(1, round(ms / STEP))
    return [ease(i / n) for i in range(1, n + 1)]


def lerp(a, b, t):
    return a + (b - a) * t


class Film:
    """Кадры с фоном, окном и подписью. Одинаковые подряд кадры склеиваются в один подлиннее."""

    def __init__(self, w, h):
        self.w, self.h = w, h
        self.frames, self.ms = [], []
        size = (w + 2 * PAD, h + PAD + CAP)
        self.base = Image.new("RGB", size, BG)
        shadow = Image.new("L", size, 0)
        ImageDraw.Draw(shadow).rounded_rectangle((PAD, PAD + 8, PAD + w, PAD + h + 8), RADIUS, fill=90)
        self.base.paste(INK, mask=shadow.filter(ImageFilter.GaussianBlur(14)))
        big = Image.new("L", (w * 4, h * 4), 0)
        ImageDraw.Draw(big).rounded_rectangle((0, 0, w * 4 - 1, h * 4 - 1), RADIUS * 4, fill=255)
        self.mask = big.resize((w, h), Image.LANCZOS)

    def add(self, view, caption, ms, prev=None, t=1.0):
        im = self.base.copy()
        im.paste(view, (PAD, PAD), self.mask)
        # старая подпись гаснет в первой половине перехода, новая проявляется во второй
        text, a = (caption, 1.0) if prev in (None, caption) else (prev, 1 - 2 * t) if t < 0.5 else (caption, 2 * t - 1)
        size = 27
        while font(size).getlength(text) > self.w:
            size -= 1
        color = tuple(round(lerp(b, i, a)) for b, i in zip(BG, INK))
        ImageDraw.Draw(im).text((im.width / 2, PAD + self.h + CAP / 2 + 4), text, font=font(size), fill=color, anchor="mm")
        if self.frames and ImageChops.difference(self.frames[-1], im).getbbox() is None:
            self.ms[-1] += ms
        else:
            self.frames.append(im)
            self.ms.append(ms)

    def save(self, name):
        path = DOCS / f"{name}.webp"
        self.frames[0].save(path, save_all=True, append_images=self.frames[1:], duration=self.ms, loop=0, lossless=True, quality=50, method=2)
        return f"{path.name}: {path.stat().st_size / 1024:.0f} КБ, {len(self.frames)} кадров, {sum(self.ms) / 1000:.0f} с, {self.frames[0].size}"


def cursor():
    k = 4
    im = Image.new("RGBA", (26 * k, 34 * k))
    pts = [(3, 2), (3, 25), (8.5, 20), (12.5, 29.5), (16.5, 27.8), (12.6, 18.6), (20, 18.6)]
    pts = [(x * k, y * k) for x, y in pts]
    d = ImageDraw.Draw(im)
    d.polygon(pts, fill="white")
    d.line(pts + pts[:2], fill=(20, 28, 34), width=int(1.6 * k), joint="curve")
    return im.resize((26, 34), Image.LANCZOS)


def ui(src, name, size, scenes):
    w, h = size
    film, arrow = Film(w, h), cursor()
    pages = {s["file"]: Image.open(src / s["file"]).convert("RGB") for s in scenes}
    pos = [w * 0.62, h * 0.72]

    def view(s, y):
        im = Image.new("RGB", (w, h), PAGE)
        im.paste(pages[s["file"]], (0, -round(y)))
        return im

    def point(im, p, press=0.0):
        if press:
            r = 8 + 16 * press
            dot = Image.new("L", (w, h), 0)
            ImageDraw.Draw(dot).ellipse((p[0] - r, p[1] - r, p[0] + r, p[1] + r), fill=round(110 * (1 - press)))
            im.paste((111, 179, 211), mask=dot)
        im.paste(arrow, (round(p[0]) - 3, round(p[1]) - 2), arrow)
        return im

    prev = None
    for s in scenes:
        cap, y = s["caption"], s["scroll"]
        if prev and not s["quick"]:
            a, b, old = view(prev, prev["scroll"]), view(s, y), prev["caption"]
            if y != prev["scroll"]:  # прокрутка, а содержимое меняется по пути
                for t in steps(800):
                    at = lerp(prev["scroll"], y, t)
                    film.add(point(Image.blend(view(prev, at), view(s, at), t), pos), cap, STEP, old, t)
            else:
                for t in steps(360):
                    film.add(point(Image.blend(a, b, t), pos), cap, STEP, old, t)
        elif prev and prev["caption"] != cap:
            for t in steps(240):
                film.add(point(view(s, y), pos), cap, STEP, prev["caption"], t)
        film.add(point(view(s, y), pos), cap, s["hold"])
        if s["click"]:
            start, end = pos, [s["click"][0], s["click"][1] - y]
            for t in steps(640):
                pos = [lerp(start[0], end[0], t), lerp(start[1], end[1], t)]
                film.add(point(view(s, y), pos), cap, STEP)
            for i in range(1, 7):
                film.add(point(view(s, y), pos, i / 6), cap, STEP)
        prev = s
    # мягкий возврат к началу
    first, last = scenes[0], scenes[-1]
    start, home = pos, [w * 0.62, h * 0.72]
    for t in steps(600):
        p = [lerp(start[0], home[0], t), lerp(start[1], home[1], t)]
        film.add(point(Image.blend(view(last, last["scroll"]), view(first, first["scroll"]), t), p), first["caption"], STEP, last["caption"], t)
    return film.save(name)


def bot(src, size, header, height, items):
    w, h = size
    film, full = Film(w, h), Image.open(src / "bot.png").convert("RGB")
    head, gap = full.crop((0, 0, w, header)), 8
    crop = [full.crop((0, it["top"], w, it["bottom"])) for it in items]

    def view(done, new, t, edit, tap=None):
        """Чат: done уже на месте, new проявляется снизу, а если edit, то сменяет последнее сообщение."""
        base = done[:-1] if edit else done
        old = done[-1] if edit else None
        y0 = header + 14 + sum(c.height + gap for c in base)
        was = y0 + old.height if edit else y0 - gap
        off = max(0, lerp(max(0, was + 14 - h), max(0, y0 + new.height + 14 - h), t))
        im = Image.new("RGB", (w, h), PAGE)
        y = header + 14 - round(off)
        for c in base:
            if y + c.height > 0:
                im.paste(c, (0, y))
            y += c.height + gap
        if edit:
            box = (w, max(old.height, new.height))
            a, b = Image.new("RGB", box, PAGE), Image.new("RGB", box, PAGE)
            a.paste(old), b.paste(new)
            im.paste(Image.blend(a, b, t), (0, y))
        else:
            im.paste(Image.blend(Image.new("RGB", new.size, PAGE), new, t), (0, y + round(14 * (1 - t))))
        if tap:
            r, (tx, ty) = 10 + 26 * tap[1], tap[0]
            dot = Image.new("L", (w, h), 0)
            ImageDraw.Draw(dot).ellipse((tx - r, y + ty - r, tx + r, y + ty + r), fill=round(150 * (1 - tap[1])))
            im.paste((160, 215, 240), mask=dot)
        im.paste(head, (0, 0))
        return im

    prev, done = None, []
    for it, new in zip(items, crop):
        for t in steps(400):
            film.add(view(done, new, t, it["edit"]), it["caption"], STEP, prev, t)
        film.add(view(done, new, 1, it["edit"]), it["caption"], it["hold"])
        if it["tap"]:
            for i in range(1, 9):
                film.add(view(done, new, 1, it["edit"], (it["tap"], i / 8)), it["caption"], STEP)
        done = (done[:-1] if it["edit"] else done) + [new]
        prev = it["caption"]
    end, empty = view(done[:-1], done[-1], 1, False), Image.new("RGB", (w, h), PAGE)
    empty.paste(head, (0, 0))
    for t in steps(480):
        film.add(Image.blend(end, empty, t), items[0]["caption"], STEP, prev, t)
    return film.save("bot")


def job(args):
    src, name, d = args
    return bot(src, **d) if name == "bot" else ui(src, name, **d)


if __name__ == "__main__":
    sys.stdout.reconfigure(encoding="utf-8")
    src = Path(sys.argv[1])
    data = json.loads((src / "scenes.json").read_text("utf-8"))
    names = sys.argv[2:] or list(data)
    with ProcessPoolExecutor() as pool:
        for line in pool.map(job, [(src, n, data[n]) for n in names]):
            print(line)
