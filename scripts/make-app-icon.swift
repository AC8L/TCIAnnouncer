// Draws the app icon and writes every size of it into the asset catalog.
// Run from the repository root: swift scripts/make-app-icon.swift
import CoreGraphics
import Foundation
import ImageIO

let catalog = "apple/TCIAnnouncer/Assets.xcassets/AppIcon.appiconset"
let colorSpace = CGColorSpace(name: CGColorSpace.sRGB)!

func color(_ red: CGFloat, _ green: CGFloat, _ blue: CGFloat) -> CGColor {
    CGColor(colorSpace: colorSpace, components: [red, green, blue, 1])!
}

/// Draws an antenna mast with broadcast arcs, in units of a 1024-point square.
func drawIcon(in context: CGContext, macOS: Bool) {
    context.setFillColor(color(0.06, 0.29, 0.47))
    if macOS {
        // macOS icons bring their own rounded shape and the margin around it.
        let plate = CGRect(x: 100, y: 100, width: 824, height: 824)
        context.addPath(CGPath(roundedRect: plate, cornerWidth: 185, cornerHeight: 185, transform: nil))
        context.fillPath()
        context.translateBy(x: 100, y: 100)
        context.scaleBy(x: 824 / 1024, y: 824 / 1024)
    } else {
        // iOS rounds the corners itself.
        context.fill(CGRect(x: 0, y: 0, width: 1024, height: 1024))
    }

    let top = CGPoint(x: 512, y: 610)
    context.setLineCap(.round)
    context.setLineJoin(.round)
    context.setStrokeColor(color(1, 1, 1))
    context.setFillColor(color(1, 1, 1))

    // The mast: two legs and two crossbars.
    context.setLineWidth(52)
    context.move(to: CGPoint(x: 372, y: 210))
    context.addLine(to: top)
    context.addLine(to: CGPoint(x: 652, y: 210))
    context.strokePath()
    context.setLineWidth(34)
    for y in [300.0, 430.0] {
        let half = 140 * (610 - y) / 400
        context.move(to: CGPoint(x: 512 - half, y: y))
        context.addLine(to: CGPoint(x: 512 + half, y: y))
    }
    context.strokePath()
    context.fillEllipse(in: CGRect(x: top.x - 62, y: top.y - 62, width: 124, height: 124))

    // The waves, to both sides.
    context.setStrokeColor(color(1, 0.76, 0.28))
    context.setLineWidth(48)
    for radius in [180.0, 300.0] {
        for middle in [0.0, Double.pi] {
            let start = middle - 0.75, end = middle + 0.75
            context.move(to: CGPoint(x: top.x + radius * cos(start), y: top.y + radius * sin(start)))
            context.addArc(center: top, radius: radius, startAngle: start, endAngle: end, clockwise: false)
        }
    }
    context.strokePath()
}

func writeIcon(named name: String, pixels: Int, macOS: Bool) throws {
    // The iOS icon must not have an alpha channel.
    let alpha: CGImageAlphaInfo = macOS ? .premultipliedLast : .noneSkipLast
    let context = CGContext(data: nil, width: pixels, height: pixels, bitsPerComponent: 8, bytesPerRow: 0,
                            space: colorSpace, bitmapInfo: alpha.rawValue)!
    context.scaleBy(x: CGFloat(pixels) / 1024, y: CGFloat(pixels) / 1024)
    drawIcon(in: context, macOS: macOS)

    let url = URL(fileURLWithPath: catalog).appendingPathComponent(name)
    let destination = CGImageDestinationCreateWithURL(url as CFURL, "public.png" as CFString, 1, nil)!
    CGImageDestinationAddImage(destination, context.makeImage()!, nil)
    guard CGImageDestinationFinalize(destination) else { throw CocoaError(.fileWriteUnknown) }
}

try FileManager.default.createDirectory(atPath: catalog, withIntermediateDirectories: true)

try writeIcon(named: "ios-1024.png", pixels: 1024, macOS: false)
var images = [["filename": "ios-1024.png", "idiom": "universal", "platform": "ios", "size": "1024x1024"]]
for points in [16, 32, 128, 256, 512] {
    for scale in [1, 2] {
        let name = "mac-\(points)@\(scale)x.png"
        try writeIcon(named: name, pixels: points * scale, macOS: true)
        images.append(["filename": name, "idiom": "mac", "scale": "\(scale)x", "size": "\(points)x\(points)"])
    }
}

let contents: [String: Any] = ["images": images, "info": ["author": "xcode", "version": 1]]
let json = try JSONSerialization.data(withJSONObject: contents, options: [.prettyPrinted, .sortedKeys])
try json.write(to: URL(fileURLWithPath: catalog).appendingPathComponent("Contents.json"))
