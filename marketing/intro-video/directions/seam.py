"""Compares the step over the end of each loop with a normal step: python3 seam.py <name> ..."""

import io
import subprocess
import sys

from PIL import Image, ImageChops, ImageStat


def frame(name, index):
    command = ["ffmpeg", "-loglevel", "error", "-i", f"renders/directions/{name}.mp4", "-vf", f"select=eq(n\\,{index})"]
    command += ["-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "-"]
    return Image.open(io.BytesIO(subprocess.run(command, capture_output=True, check=True).stdout)).convert("RGB")


def difference(a, b):
    return round(sum(ImageStat.Stat(ImageChops.difference(a, b)).mean) / 3, 3)


for name in sys.argv[1:]:
    before, last, first, second = (frame(name, i) for i in (718, 719, 0, 1))
    print(name, "step", difference(before, last), "seam", difference(last, first), "next step", difference(first, second))
