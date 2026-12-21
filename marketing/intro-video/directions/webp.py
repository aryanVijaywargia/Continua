"""Writes the README preview: python3 webp.py in.mp4 out.webp <width> <fps> <quality>"""

import subprocess
import sys

from PIL import Image

source, target, width, fps, quality = sys.argv[1], sys.argv[2], *map(int, sys.argv[3:6])
height = width * 9 // 16
command = ["ffmpeg", "-loglevel", "error", "-i", source, "-vf"]
command += [f"fps={fps},scale={width}:{height}:flags=lanczos:in_color_matrix=bt709,format=rgb24", "-f", "rawvideo", "-"]
raw = subprocess.run(command, capture_output=True, check=True).stdout
size = width * height * 3
frames = [Image.frombytes("RGB", (width, height), raw[i : i + size]) for i in range(0, len(raw), size)]
frames[0].save(target, save_all=True, append_images=frames[1:], duration=1000 // fps, loop=0, quality=quality, method=4)
print(len(frames), "frames")
