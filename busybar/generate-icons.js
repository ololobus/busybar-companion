// Recreate the menu icons at their native pixel sizes: node busybar/generate-icons.js
const fs = require("node:fs");
const path = require("node:path");
const { crc32, deflateSync } = require("node:zlib");

const appmeta = path.join(__dirname, "app.busybarcompanion.monitor", "appmeta");

// Original pixel-art gopher. The small face uses cyan shading, large eyes
// and buck teeth instead of attempting to squeeze in the entire mascot.
const front = [
    ".b....H.",
    "bBHHHHHH",
    "bWWBBWWH",
    "bWkBBkWH",
    "bBBnnBBH",
    "bBmmmmBH",
    ".bBttBH.",
    "..bbbb.."
];
const frontPalette = {
    ".": [0, 0, 0, 0],
    b: [20, 113, 153, 255],
    B: [40, 179, 209, 255],
    H: [115, 222, 240, 255],
    W: [244, 255, 255, 255],
    k: [20, 35, 44, 255],
    n: [99, 60, 43, 255],
    m: [225, 180, 130, 255],
    t: [255, 246, 222, 255]
};

// A separately drawn silhouette for the monochrome rear screen. Transparent
// cutouts preserve the eyes, nose and teeth at the recommended single shade.
const back = [
    ".g.......g.",
    "ggg.....ggg",
    ".ggggggggg.",
    "gg..ggg..gg",
    "gg.ggggg.gg",
    "ggggggggggg",
    "gggg...gggg",
    "ggggggggggg",
    ".gg.ggg.gg.",
    "..ggggggg..",
    "...ggggg..."
];
const backPalette = { ".": [0, 0], g: [136, 255] };

function chunk(type, data) {
    const name = Buffer.from(type, "ascii");
    const length = Buffer.alloc(4);
    const checksum = Buffer.alloc(4);
    length.writeUInt32BE(data.length);
    checksum.writeUInt32BE(crc32(Buffer.concat([name, data])));
    return Buffer.concat([length, name, data, checksum]);
}

function png(rows, palette, size, colorType) {
    if (rows.length !== size || rows.some(row => row.length !== size)) {
        throw new Error(`Icon must be ${size}×${size}`);
    }
    const header = Buffer.alloc(13);
    header.writeUInt32BE(size, 0);
    header.writeUInt32BE(size, 4);
    header[8] = 8; // bits per channel
    header[9] = colorType; // 6 = RGBA; 4 = grayscale + alpha
    const scanlines = rows.map(row => Buffer.from([
        0, // unfiltered scanline
        ...[...row].flatMap(pixel => {
            if (!palette[pixel]) throw new Error(`Unknown pixel: ${pixel}`);
            return palette[pixel];
        })
    ]));
    return Buffer.concat([
        Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]),
        chunk("IHDR", header),
        chunk("IDAT", deflateSync(Buffer.concat(scanlines))),
        chunk("IEND", Buffer.alloc(0))
    ]);
}

fs.writeFileSync(path.join(appmeta, "icon_front_8x8.png"), png(front, frontPalette, 8, 6));
fs.writeFileSync(path.join(appmeta, "icon_back_11x11.png"), png(back, backPalette, 11, 4));
