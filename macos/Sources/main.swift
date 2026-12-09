import AppKit
import ServiceManagement
import WebKit

final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate,
    WKNavigationDelegate, WKUIDelegate {
    private let engine = Engine()
    private let watcher = DriveWatcher()
    private let appearance = Appearance()
    private var menuBarAppearance: NSKeyValueObservation?
    private var window: NSWindow!
    private var webView: WKWebView!
    private var statusItem: NSStatusItem!
    private var status: Status?
    private var loginItemError: String?

    func applicationDidFinishLaunching(_ note: Notification) {
        NSApp.mainMenu = mainMenu()
        makeWindow()
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        statusItem.menu = NSMenu()
        statusItem.menu!.delegate = self
        appearance.onChange = { [weak self] in self?.render() }
        menuBarAppearance = statusItem.button?.observe(\.effectiveAppearance) { [weak self] _, _ in self?.render() }
        appearance.applyDockIcon()
        render()

        watcher.kick = { [weak self] id in self?.engine.request("POST", "/api/drives/\(id)/sync") }
        engine.onEvent = { [weak self] event in
            switch event {
            case .ready(let url): self?.webView.load(URLRequest(url: url))
            case .exited(let log): self?.engineDied(log)
            }
        }
        engine.start()
        let timer = Timer(timeInterval: 2, repeats: true) { [weak self] _ in self?.poll() }
        RunLoop.main.add(timer, forMode: .common)
        showWindow()
        #if DEBUG
        DistributedNotificationCenter.default().addObserver(forName: .init("io.github.yoonsoli.tailbox.debug"), object: nil,
                                                            queue: .main) { [weak self] n in self?.debugCommand(n.object as? String ?? "") }
        #endif
    }

    #if DEBUG
    private func debugCommand(_ cmd: String) {
        // Notifications are not delivered while a menu is tracking, so "menu" closes itself.
        let menu = statusItem.menu!
        switch cmd {
        case "close": window.performClose(nil)
        case "menu":
            let t = Timer(timeInterval: 3, repeats: false) { _ in menu.cancelTracking() }
            RunLoop.main.add(t, forMode: .common)
            statusItem.button?.performClick(nil)
        case "quit": NSApp.terminate(nil)
        case let c where c.hasPrefix("js:"): webView.evaluateJavaScript(String(c.dropFirst(3)))
        case let c where c.hasPrefix("snap:"): snapshot(to: URL(fileURLWithPath: String(c.dropFirst(5)), isDirectory: true))
        case let c where c.hasPrefix("send:"): NSApp.sendAction(Selector(String(c.dropFirst(5))), to: nil, from: nil)
        case let c where c.hasPrefix("item:"):
            menuNeedsUpdate(menu)
            if let i = menu.items.firstIndex(where: { $0.title == c.dropFirst(5) }) { menu.performActionForItem(at: i) }
            let line = "loginItem status=\(SMAppService.mainApp.status.rawValue) error=\(loginItemError ?? "none")\n"
            FileManager.default.createFile(atPath: "/tmp/tailbox-debug.txt", contents: Data(line.utf8))
        default: break
        }
    }

    // Writes what the app is showing without a screen capture, which would need the Screen Recording permission.
    private func snapshot(to dir: URL) {
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        func write(_ name: String, _ size: NSSize, _ draw: @escaping (NSRect) -> Void) {
            let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(size.width), pixelsHigh: Int(size.height),
                                       bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                                       colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
            NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
            draw(NSRect(origin: .zero, size: size))
            NSGraphicsContext.current = nil
            try? rep.representation(using: .png, properties: [:])!.write(to: dir.appendingPathComponent(name))
        }
        write("dock.png", NSSize(width: 256, height: 256)) { NSApp.applicationIconImage.draw(in: $0) }
        // Rows: light bar, dark bar. Columns: the live button image, then idle, syncing, attention in the saved colour mode.
        let states: [Overall] = [.idle, .syncing, .attention]
        let live = statusItem.button?.image
        write("menubar.png", NSSize(width: 4 * 96, height: 2 * 96)) { [appearance] _ in
            for (row, dark) in [true, false].enumerated() {
                NSColor(white: dark ? 0.18 : 0.94, alpha: 1).setFill()
                NSRect(x: 0, y: row * 96, width: 4 * 96, height: 96).fill()
                let images = [live] + states.map { StatusIcon.image($0, tint: appearance.menuBarTint(dark: dark)) }
                for (col, image) in images.enumerated() {
                    image?.draw(in: NSRect(x: col * 96 + 12, y: row * 96 + 12, width: 72, height: 72))
                }
            }
        }
        webView.takeSnapshot(with: nil) { image, _ in
            guard let image else { return }
            write("window.png", NSSize(width: image.size.width * 2, height: image.size.height * 2)) { image.draw(in: $0) }
        }
    }
    #endif

    func applicationWillTerminate(_ note: Notification) {
        engine.stop()
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows: Bool) -> Bool {
        showWindow()
        return true
    }


    private func makeWindow() {
        let config = WKWebViewConfiguration()
        config.applicationNameForUserAgent = "TailBoxApp"
        appearance.install(in: config)
        #if DEBUG
        config.preferences.setValue(true, forKey: "developerExtrasEnabled")
        #endif
        webView = WKWebView(frame: .zero, configuration: config)
        webView.navigationDelegate = self
        webView.uiDelegate = self
        #if DEBUG
        if #available(macOS 13.3, *) { webView.isInspectable = true }
        #endif

        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1040, height: 700),
                          styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
                          backing: .buffered, defer: false)
        window.title = "TailBox"
        window.titlebarAppearsTransparent = true
        window.titleVisibility = .hidden
        window.minSize = NSSize(width: 900, height: 600)
        window.isReleasedWhenClosed = false
        window.delegate = self

        let content = NSView()
        webView.frame = content.bounds
        webView.autoresizingMask = [.width, .height]
        content.addSubview(webView)
        let strip = DragStrip(frame: NSRect(x: 0, y: content.bounds.height - 28, width: content.bounds.width, height: 28))
        strip.autoresizingMask = [.width, .minYMargin]
        content.addSubview(strip)
        window.contentView = content
        window.initialFirstResponder = webView
        window.center()
        window.setFrameAutosaveName("TailBoxMain")
    }

    private func showWindow() {
        NSApp.setActivationPolicy(.regular)
        appearance.applyDockIcon()
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        window.orderOut(nil)
        NSApp.setActivationPolicy(.accessory)
        return false
    }


    private func isEngine(_ url: URL?) -> Bool {
        guard let url, let origin = engine.origin else { return false }
        return url.host == origin.host && url.port == origin.port
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard let url = action.request.url, action.targetFrame?.isMainFrame == true, !isEngine(url),
              ["http", "https", "mailto"].contains(url.scheme) else {
            return decisionHandler(.allow)
        }
        NSWorkspace.shared.open(url)
        decisionHandler(.cancel)
    }

    func webView(_ webView: WKWebView, createWebViewWith config: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = action.request.url { NSWorkspace.shared.open(url) }
        return nil
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.beginSheetModal(for: window) { _ in completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "확인")
        alert.addButton(withTitle: "취소")
        alert.beginSheetModal(for: window) { completionHandler($0 == .alertFirstButtonReturn) }
    }


    private func engineDied(_ log: String) {
        status = nil
        render()
        showWindow()
        let alert = NSAlert()
        alert.alertStyle = .critical
        alert.messageText = "TailBox 엔진이 멈췄습니다"
        alert.informativeText = log.isEmpty ? "엔진이 아무 출력 없이 종료되었습니다." : log
        alert.addButton(withTitle: "다시 시작")
        alert.addButton(withTitle: "종료")
        alert.addButton(withTitle: "로그 보기")
        switch alert.runModal() {
        case .alertFirstButtonReturn: engine.start()
        case .alertThirdButtonReturn:
            NSWorkspace.shared.open(Engine.logURL)
            engine.start()
        default: NSApp.terminate(nil)
        }
    }

    private func poll() {
        guard engine.origin != nil else { return }
        engine.status { [weak self] s in
            guard let self else { return }
            self.status = s
            if let s { self.watcher.watch(s.drives) }
            self.render()
        }
    }


    private func render() {
        guard let button = statusItem.button else { return }
        let dark = button.effectiveAppearance.bestMatch(from: [.aqua, .darkAqua]) == .darkAqua
        button.image = StatusIcon.image(Overall(status), tint: appearance.menuBarTint(dark: dark))
        button.appearsDisabled = status == nil
        button.toolTip = summary
    }

    private var summary: String {
        guard let status else { return engine.origin == nil ? "엔진 시작 중…" : "엔진 응답 없음" }
        switch Overall(status) {
        case .idle where status.drives.isEmpty: return "드라이브 없음"
        case .idle where status.drives.allSatisfy({ $0.state == .paused }): return "일시정지됨"
        case .idle: return "모두 최신 상태"
        case .syncing: return "동기화 중…"
        case .attention: return "확인이 필요합니다"
        }
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        let header = NSMenuItem(title: summary, action: nil, keyEquivalent: "")
        header.isEnabled = false
        menu.addItem(header)
        menu.addItem(.separator())
        menu.addItem(item("TailBox 열기", #selector(openWindow)))

        let drives = status?.drives ?? []
        if !drives.isEmpty {
            menu.addItem(.separator())
            for d in drives {
                let i = item("Finder에서 열기: \(d.name)", #selector(openInFinder(_:)))
                i.representedObject = d.local
                menu.addItem(i)
            }
            menu.addItem(.separator())
            let allPaused = drives.allSatisfy { $0.state == .paused }
            let i = item(allPaused ? "모두 재개" : "모두 일시정지", #selector(togglePauseAll(_:)))
            i.representedObject = !allPaused
            menu.addItem(i)
        }

        menu.addItem(.separator())
        menu.addItem(item("모양…", #selector(openAppearance)))
        let login = item("로그인 시 자동 실행", #selector(toggleLoginItem))
        switch SMAppService.mainApp.status {
        case .enabled: login.state = .on
        case .requiresApproval:
            login.state = .mixed
            login.toolTip = "시스템 설정 > 일반 > 로그인 항목에서 TailBox를 허용해 주세요."
        default: login.state = .off
        }
        if let loginItemError { login.toolTip = loginItemError }
        menu.addItem(login)
        menu.addItem(.separator())
        menu.addItem(item("TailBox 종료", #selector(NSApplication.terminate(_:)), target: NSApp))
    }

    private func item(_ title: String, _ action: Selector, target: AnyObject? = nil) -> NSMenuItem {
        let i = NSMenuItem(title: title, action: action, keyEquivalent: "")
        i.target = target ?? self
        return i
    }

    @objc private func openWindow() { showWindow() }

    @objc private func openAppearance() {
        showWindow()
        webView.evaluateJavaScript("location.hash = '#/appearance'")
    }

    @objc private func openInFinder(_ sender: NSMenuItem) {
        guard let path = sender.representedObject as? String else { return }
        NSWorkspace.shared.open(URL(fileURLWithPath: path, isDirectory: true))
    }

    @objc private func togglePauseAll(_ sender: NSMenuItem) {
        guard let paused = sender.representedObject as? Bool else { return }
        for d in status?.drives ?? [] {
            engine.request("PATCH", "/api/drives/\(d.id)", json: ["paused": paused]) { [weak self] _ in self?.poll() }
        }
    }

    @objc private func toggleLoginItem() {
        let service = SMAppService.mainApp
        do {
            if service.status == .enabled { try service.unregister() } else { try service.register() }
            loginItemError = nil
            if service.status == .requiresApproval { SMAppService.openSystemSettingsLoginItems() }
        } catch {
            loginItemError = "로그인 항목을 바꾸지 못했습니다: \(error.localizedDescription)"
        }
    }


    private func mainMenu() -> NSMenu {
        let bar = NSMenu()
        func submenu(_ title: String, _ items: [NSMenuItem]) -> NSMenu {
            let menu = NSMenu(title: title)
            items.forEach(menu.addItem)
            let holder = NSMenuItem()
            holder.submenu = menu
            bar.addItem(holder)
            return menu
        }
        func key(_ title: String, _ action: Selector, _ key: String, _ mods: NSEvent.ModifierFlags = .command) -> NSMenuItem {
            let i = NSMenuItem(title: title, action: action, keyEquivalent: key)
            i.keyEquivalentModifierMask = mods
            return i
        }
        let open = key("TailBox 열기", #selector(openWindow), "0")
        open.target = self
        _ = submenu("TailBox", [
            key("TailBox에 관하여", #selector(NSApplication.orderFrontStandardAboutPanel(_:)), ""),
            .separator(),
            open,
            .separator(),
            key("TailBox 가리기", #selector(NSApplication.hide(_:)), "h"),
            key("기타 가리기", #selector(NSApplication.hideOtherApplications(_:)), "h", [.command, .option]),
            key("모두 보기", #selector(NSApplication.unhideAllApplications(_:)), ""),
            .separator(),
            key("TailBox 종료", #selector(NSApplication.terminate(_:)), "q"),
        ])
        _ = submenu("편집", [
            key("실행 취소", Selector(("undo:")), "z"),
            key("실행 복귀", Selector(("redo:")), "z", [.command, .shift]),
            .separator(),
            key("오려두기", #selector(NSText.cut(_:)), "x"),
            key("복사하기", #selector(NSText.copy(_:)), "c"),
            key("붙여넣기", #selector(NSText.paste(_:)), "v"),
            key("모두 선택", #selector(NSText.selectAll(_:)), "a"),
        ])
        NSApp.windowsMenu = submenu("윈도우", [
            key("최소화", #selector(NSWindow.performMiniaturize(_:)), "m"),
            key("확대/축소", #selector(NSWindow.performZoom(_:)), ""),
            key("닫기", #selector(NSWindow.performClose(_:)), "w"),
        ])
        return bar
    }
}

final class DragStrip: NSView {
    override func mouseDown(with event: NSEvent) {
        guard event.clickCount == 2 else { return window?.performDrag(with: event) ?? () }
        switch UserDefaults.standard.string(forKey: "AppleActionOnDoubleClick") {
        case "Minimize": window?.performMiniaturize(nil)
        case "None": break
        default: window?.performZoom(nil)
        }
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.run()
