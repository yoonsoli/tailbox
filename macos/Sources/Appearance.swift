import AppKit
import WebKit

// Icon variant and menu bar colour, picked on the console's 모양 page.
// The palette table is web/src/ui/icon-palettes.json, copied by scripts/build.sh to Resources/Icons/palettes.json
// next to one AppIcon-<variant>.icns per variant.
final class Appearance: NSObject, WKScriptMessageHandler {
    enum MenuBarColor: String { case system, palette }

    struct Tint: Decodable {
        let accent: String
        let warning: String
    }

    private struct Palette: Decodable {
        let id: String
        let onLight: Tint
        let onDark: Tint
    }

    private static let variantKey = "iconVariant"
    private static let menuBarKey = "menuBarIconColor"
    private let defaults = UserDefaults.standard
    private let palettes: [Palette] = Bundle.main.url(forResource: "palettes", withExtension: "json", subdirectory: "Icons")
        .flatMap { try? Data(contentsOf: $0) }
        .flatMap { try? JSONDecoder().decode([Palette].self, from: $0) } ?? []
    private weak var content: WKUserContentController?

    private(set) var variant: String
    private(set) var menuBarColor: MenuBarColor
    var onChange: (() -> Void)?

    override init() {
        let fallback = Bundle.main.object(forInfoDictionaryKey: "TBDefaultIconVariant") as? String ?? "0-classic"
        variant = UserDefaults.standard.string(forKey: Self.variantKey) ?? fallback
        menuBarColor = UserDefaults.standard.string(forKey: Self.menuBarKey).flatMap(MenuBarColor.init) ?? .system
        super.init()
        if Self.iconURL(variant) == nil { variant = fallback }
    }

    private static func iconURL(_ variant: String) -> URL? {
        Bundle.main.url(forResource: "AppIcon-\(variant)", withExtension: "icns", subdirectory: "Icons")
    }

    func install(in config: WKWebViewConfiguration) {
        content = config.userContentController
        config.userContentController.add(self, name: "appearance")
        publish()
    }

    // The page reads window.tailboxAppearance at load, so a reload after a change still sees the saved choice.
    private func publish() {
        guard let content else { return }
        let state = ["variant": variant, "menubar": menuBarColor.rawValue]
        let json = String(decoding: try! JSONSerialization.data(withJSONObject: state), as: UTF8.self)
        content.removeAllUserScripts()
        content.addUserScript(WKUserScript(source: "window.tailboxAppearance = \(json);",
                                           injectionTime: .atDocumentStart, forMainFrameOnly: true))
    }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let body = message.body as? [String: Any],
              let v = body["variant"] as? String, Self.iconURL(v) != nil,
              let m = (body["menubar"] as? String).flatMap(MenuBarColor.init) else { return }
        variant = v
        menuBarColor = m
        defaults.set(v, forKey: Self.variantKey)
        defaults.set(m.rawValue, forKey: Self.menuBarKey)
        publish()
        applyDockIcon()
        onChange?()
    }

    func applyDockIcon() {
        NSApp.applicationIconImage = Self.iconURL(variant).flatMap(NSImage.init(contentsOf:))
    }

    /// nil means the stock template icon.
    func menuBarTint(dark: Bool) -> (accent: NSColor, warning: NSColor)? {
        guard menuBarColor == .palette, let p = palettes.first(where: { $0.id == variant }) else { return nil }
        let t = dark ? p.onDark : p.onLight
        return (NSColor(hex: t.accent), NSColor(hex: t.warning))
    }
}

private extension NSColor {
    convenience init(hex: String) {
        let v = UInt32(hex.dropFirst(), radix: 16) ?? 0
        self.init(srgbRed: CGFloat(v >> 16 & 0xFF) / 255, green: CGFloat(v >> 8 & 0xFF) / 255,
                  blue: CGFloat(v & 0xFF) / 255, alpha: 1)
    }
}

enum StatusIcon {
    // MenuBar.png is brand/v5/glyph.svg on a 24-unit grid, drawn at 18 pt. Saturn leaves the lower right corner
    // empty, so the state badge sits there: a hollow circle while syncing, a filled dot when something needs attention.
    private static let base = Bundle.main.image(forResource: "MenuBar")

    static func image(_ state: Overall, tint: (accent: NSColor, warning: NSColor)? = nil) -> NSImage {
        let img = NSImage(size: NSSize(width: 18, height: 18), flipped: true) { rect in
            base?.draw(in: rect, from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
            (tint?.accent ?? .black).set()
            if tint != nil { rect.fill(using: .sourceAtop) }
            let u: CGFloat = 18 / 24
            let badge = NSRect(x: 16.8 * u, y: 16.8 * u, width: 5.4 * u, height: 5.4 * u)
            switch state {
            case .idle:
                break
            case .syncing:
                let ring = NSBezierPath(ovalIn: badge.insetBy(dx: 0.65 * u, dy: 0.65 * u))
                ring.lineWidth = 1.3 * u
                ring.stroke()
            case .attention:
                tint?.warning.set()
                NSBezierPath(ovalIn: badge).fill()
            }
            return true
        }
        img.isTemplate = tint == nil
        img.accessibilityDescription = "TailBox"
        return img
    }
}
