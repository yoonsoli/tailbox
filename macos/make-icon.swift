// Renders every TailBox icon from the SVGs in brand/v5 (needs macOS 14+ to read SVG).
// Usage:
//   make-icon iconset ICON.svg OUT.iconset          Mac app icon sizes for iconutil
//   make-icon menubar GLYPH.svg OUTDIR              MenuBar.png and MenuBar@2x.png (18 pt template)
//   make-icon web ICON.svg OUTDIR                   apple-touch-icon.png, icon-192.png, icon-512.png
import AppKit

// The tile occupies x/y 100...924 of the 1024 canvas in every icon-<variant>.svg.
let tileRect = NSRect(x: 100, y: 100, width: 824, height: 824)

func load(_ path: String) -> NSImage {
    guard let img = NSImage(contentsOf: URL(fileURLWithPath: path)) else {
        FileHandle.standardError.write("cannot read \(path) (SVG needs macOS 14+)\n".data(using: .utf8)!)
        exit(1)
    }
    return img
}

func png(_ px: Int, _ draw: (NSRect) -> Void) -> Data {
    let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: px, pixelsHigh: px, bitsPerSample: 8,
                               samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                               colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
    NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
    NSGraphicsContext.current!.imageInterpolation = .high
    draw(NSRect(x: 0, y: 0, width: px, height: px))
    NSGraphicsContext.current = nil
    return rep.representation(using: .png, properties: [:])!
}

func write(_ data: Data, _ dir: URL, _ name: String) throws {
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    try data.write(to: dir.appendingPathComponent(name))
}

let args = CommandLine.arguments
guard args.count == 4 else {
    FileHandle.standardError.write("usage: make-icon iconset|menubar|web SVG OUT\n".data(using: .utf8)!)
    exit(2)
}
let img = load(args[2])
let out = URL(fileURLWithPath: args[3])
let scale = img.size.width / 1024

switch args[1] {
case "iconset":
    for pt in [16, 32, 128, 256, 512] {
        try write(png(pt) { img.draw(in: $0) }, out, "icon_\(pt)x\(pt).png")
        try write(png(pt * 2) { img.draw(in: $0) }, out, "icon_\(pt)x\(pt)@2x.png")
    }
case "menubar":
    try write(png(18) { img.draw(in: $0) }, out, "MenuBar.png")
    try write(png(36) { img.draw(in: $0) }, out, "MenuBar@2x.png")
case "web":
    let tile = NSRect(x: tileRect.minX * scale, y: tileRect.minY * scale,
                      width: tileRect.width * scale, height: tileRect.height * scale)
    // iOS applies its own rounded mask and shows black through transparent pixels,
    // so the touch icon is the tile cropped edge to edge on an opaque fill.
    try write(png(180) { r in
        NSColor(srgbRed: 0.07, green: 0.47, blue: 0.42, alpha: 1).setFill()
        r.fill()
        img.draw(in: r.insetBy(dx: -r.width * 0.06, dy: -r.height * 0.06), from: tile, operation: .sourceOver, fraction: 1)
    }, out, "apple-touch-icon.png")
    for px in [192, 512] {
        try write(png(px) { img.draw(in: $0, from: tile, operation: .sourceOver, fraction: 1) }, out, "icon-\(px).png")
    }
default:
    FileHandle.standardError.write("unknown mode \(args[1])\n".data(using: .utf8)!)
    exit(2)
}
