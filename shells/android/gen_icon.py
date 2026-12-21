#!/usr/bin/env python3
# 生成 Android 启动图标：深蓝圆角底 + 三个节点连成的网
import zlib, struct, os, math

SS = 3  # 超采样倍数
BASE = 512

def rounded_rect(x, y, w, h, r):
    # 返回点是否在圆角矩形内（归一化坐标 0..1）
    if x < 0 or y < 0 or x > w or y > h:
        return False
    cx = min(max(x, r), w - r)
    cy = min(max(y, r), h - r)
    dx, dy = x - cx, y - cy
    return dx * dx + dy * dy <= r * r

def seg_dist(px, py, ax, ay, bx, by):
    vx, vy = bx - ax, by - ay
    wx, wy = px - ax, py - ay
    L = vx * vx + vy * vy
    t = 0.0 if L == 0 else max(0.0, min(1.0, (wx * vx + wy * vy) / L))
    dx, dy = px - (ax + t * vx), py - (ay + t * vy)
    return math.hypot(dx, dy)

def render(size):
    W = size
    px = bytearray()
    nodes = [(0.50, 0.245), (0.245, 0.755), (0.755, 0.755)]
    for j in range(W):
        px.append(0)  # PNG filter type 0
        for i in range(W):
            acc_r = acc_g = acc_b = acc_a = 0.0
            for sy in range(SS):
                for sx in range(SS):
                    x = (i + (sx + 0.5) / SS) / W
                    y = (j + (sy + 0.5) / SS) / W
                    r = g = b = a = 0.0
                    if rounded_rect(x, y, 1.0, 1.0, 0.235):
                        # 背景竖向渐变
                        t = min(1.0, max(0.0, y * 1.15))
                        r = 0x14 + (0x1f - 0x14) * t
                        g = 0x1b + (0x2f - 0x1b) * t
                        b = 0x30 + (0x52 - 0x30) * t
                        a = 255.0
                        # 连线
                        for k in range(3):
                            ax, ay = nodes[k]
                            bx, by = nodes[(k + 1) % 3]
                            d = seg_dist(x, y, ax, ay, bx, by)
                            if d < 0.020:
                                r, g, b = 0x5b, 0x8c, 0xff
                                a = 255.0
                        # 节点圆点
                        for k, (nx, ny) in enumerate(nodes):
                            d = math.hypot(x - nx, y - ny)
                            if d < 0.075:
                                if k == 0:
                                    r, g, b = 0xff, 0xff, 0xff
                                else:
                                    r, g, b = 0xdf, 0xe8, 0xff
                                a = 255.0
                        # 中心小亮点
                        if math.hypot(x - 0.5, y - 0.5) < 0.032:
                            r, g, b = 0x5b, 0x8c, 0xff
                    acc_r += r; acc_g += g; acc_b += b; acc_a += a
            n = SS * SS
            px += bytes((int(acc_r / n), int(acc_g / n), int(acc_b / n), int(acc_a / n)))
    raw = bytes(px)

    def chunk(tag, data):
        c = struct.pack(">I", len(data)) + tag + data
        return c + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)

    ihdr = struct.pack(">IIBBBBB", W, W, 8, 6, 0, 0, 0)
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) +
            chunk(b"IDAT", zlib.compress(raw, 9)) + chunk(b"IEND", b""))

here = os.path.dirname(os.path.abspath(__file__))
for dens, sz in [("mdpi", 48), ("hdpi", 72), ("xhdpi", 96), ("xxhdpi", 144), ("xxxhdpi", 192)]:
    d = os.path.join(here, "res", "mipmap-" + dens)
    os.makedirs(d, exist_ok=True)
    with open(os.path.join(d, "ic_launcher.png"), "wb") as f:
        f.write(render(sz))
    print("wrote", d)
