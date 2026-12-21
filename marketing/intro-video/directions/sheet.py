"""Joins the stills of one direction into one picture: python3 sheet.py <name>"""

import glob
import sys

from PIL import Image

files = sorted(glob.glob(f"renders/directions/{sys.argv[1]}-*.png"))
w, h, columns = 960, 540, 3
sheet = Image.new("RGB", (w * columns, h * ((len(files) + columns - 1) // columns)))
for i, name in enumerate(files):
    picture = Image.open(name).convert("RGB").resize((w, h), Image.LANCZOS)
    sheet.paste(picture, ((i % columns) * w, (i // columns) * h))
sheet.save(f"renders/directions/{sys.argv[1]}.jpg", quality=88)
print(len(files), "stills")
