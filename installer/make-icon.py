#!/usr/bin/env python3
"""Draw the original WhatsMessenger icon (installer/WhatsMessenger.ico).

A rounded green-to-blue speech bubble holding two white head-and-shoulders
silhouettes. Deliberately not derived from, and not resembling, the MSN
butterfly, the Windows Messenger buddies or the WhatsApp phone logo.

Usage: python3 installer/make-icon.py [output.ico [preview.png]]   (requires Pillow)
"""
import sys
from PIL import Image, ImageChops, ImageDraw, ImageFilter

SS = 1024  # supersampled canvas; every size is downscaled from this


def lerp(a, b, t):
    return tuple(round(x + (y - x) * t) for x, y in zip(a, b))


def draw(size=SS):
    s = size / 256.0
    # Bubble mask: rounded rectangle plus a tail at the lower left.
    mask = Image.new("L", (size, size), 0)
    d = ImageDraw.Draw(mask)
    d.rounded_rectangle([12 * s, 16 * s, 244 * s, 196 * s], radius=52 * s, fill=255)
    d.polygon([(46 * s, 170 * s), (100 * s, 190 * s), (30 * s, 244 * s)], fill=255)

    # Diagonal green -> blue gradient.
    top, bottom = (46, 196, 120), (30, 120, 220)
    grad = Image.new("RGB", (size, size))
    gp = grad.load()
    for y in range(size):
        for x in range(size):
            gp[x, y] = lerp(top, bottom, min(1.0, (x * 0.35 + y) / (size * 1.25)))

    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    # Soft drop shadow so the shape reads on light and dark taskbars.
    shadow = mask.filter(ImageFilter.GaussianBlur(6 * s)).point(lambda v: v * 0.35)
    shadow_layer = Image.new("RGBA", (size, size), (0, 0, 0, 255))
    shadow_layer.putalpha(ImageChops.offset(shadow, 0, round(4 * s)))
    img = Image.alpha_composite(img, shadow_layer)
    bubble = grad.convert("RGBA")
    bubble.putalpha(mask)
    img = Image.alpha_composite(img, bubble)

    # Subtle top highlight.
    hl = Image.new("L", (size, size), 0)
    ImageDraw.Draw(hl).rounded_rectangle([24 * s, 24 * s, 232 * s, 100 * s], radius=44 * s, fill=60)
    hl = ImageChops.multiply(hl, mask)
    white = Image.new("RGBA", (size, size), (255, 255, 255, 255))
    white.putalpha(hl)
    img = Image.alpha_composite(img, white)

    # Two people: back one translucent, front one solid white.
    def person(cx, cy, scale, alpha):
        layer = Image.new("RGBA", (size, size), (0, 0, 0, 0))
        p = ImageDraw.Draw(layer)
        r = 22 * s * scale
        p.ellipse([cx - r, cy - r, cx + r, cy + r], fill=(255, 255, 255, alpha))
        w, h = 44 * s * scale, 40 * s * scale
        top_y = cy + r + 6 * s * scale
        p.rounded_rectangle([cx - w, top_y, cx + w, top_y + h * 1.6], radius=w * 0.9, fill=(255, 255, 255, alpha))
        clip = Image.new("L", (size, size), 0)
        ImageDraw.Draw(clip).rectangle([0, 0, size, top_y + h], fill=255)
        layer.putalpha(ImageChops.multiply(layer.getchannel("A"), ImageChops.multiply(clip, mask)))
        return layer

    img = Image.alpha_composite(img, person(158 * s, 74 * s, 0.85, 170))
    img = Image.alpha_composite(img, person(104 * s, 84 * s, 1.0, 255))
    return img


def main():
    out = sys.argv[1] if len(sys.argv) > 1 else "WhatsMessenger.ico"
    big = draw()
    sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256]
    frames = [big.resize((n, n), Image.LANCZOS) for n in sizes]
    frames[-1].save(out, format="ICO", sizes=[(n, n) for n in sizes], append_images=frames[:-1])
    if len(sys.argv) > 2:
        big.resize((256, 256), Image.LANCZOS).save(sys.argv[2])
    print("wrote", out)


if __name__ == "__main__":
    main()
