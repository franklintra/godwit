import Foundation

/// What a logo needs behind it to show on black and on white.
public struct LogoTone: Hashable, Sendable {
    public enum Tile: Hashable, Sendable { case light, dark }
    public var tile: Tile
    /// It fills its square (a photo, an app's icon): no margin around it.
    public var fills: Bool
    /// The pixels that show, without the empty margins.
    public var x: Int, y: Int, width: Int, height: Int

    /// The dark tile's grey, 0 to 1: the light one is white.
    public static let darkGrey = 0.11

    /// Measures an image of 8-bit sRGB pixels, red green blue alpha, with the
    /// colours multiplied by the alpha. nil when nothing of it shows.
    public init?(rgba: UnsafeBufferPointer<UInt8>, width w: Int, height h: Int) {
        guard w > 0, h > 0, rgba.count >= w * h * 4 else { return nil }
        var (left, top, right, bottom) = (w, h, -1, -1)
        /// How much of the logo stands out on each tile, and how much there is.
        var onLight = 0.0, onDark = 0.0, all = 0.0
        let dark = Self.linear(Self.darkGrey) + 0.05
        for y in 0..<h {
            for x in 0..<w {
                let i = (y * w + x) * 4, alpha = Double(rgba[i + 3]) / 255
                guard alpha > 0.1 else { continue }
                (left, right, top, bottom) = (min(left, x), max(right, x), min(top, y), max(bottom, y))
                // Thin lines have only soft pixels: without the alpha, they have the logo's colour.
                func part(_ c: Int) -> Double { Self.table[min(255, Int(Double(rgba[i + c]) / alpha))] }
                let light = 0.2126 * part(0) + 0.7152 * part(1) + 0.0722 * part(2) + 0.05
                all += alpha
                if 1.05 / light >= Self.enough { onLight += alpha }
                if light / dark >= Self.enough { onDark += alpha }
            }
        }
        guard right >= 0, all > 0 else { return nil }
        (self.x, self.y, width, height) = (left, top, right - left + 1, bottom - top + 1)
        // White first, as the providers' own marks: a few white parts inside a colour do no harm.
        tile = onLight >= all * 0.6 || onLight >= onDark ? .light : .dark
        // The corners of an app's icon are empty; a disc or a letter leaves more.
        fills = all >= Double(width * height) * 0.9 && min(width, height) * 10 >= max(width, height) * 9
    }

    /// The contrast (WCAG) under which a part of a logo is lost.
    private static let enough = 1.8
    private static func linear(_ c: Double) -> Double { c <= 0.04045 ? c / 12.92 : pow((c + 0.055) / 1.055, 2.4) }
    private static let table = (0...255).map { linear(Double($0) / 255) }
}
