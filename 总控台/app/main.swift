import Cocoa
import WebKit

class AppDelegate: NSObject, NSApplicationDelegate {
    var window: NSWindow!
    var webView: WKWebView!
    var shellProc: Process?
    var pipe: Pipe?

    func applicationDidFinishLaunching(_ notification: Notification) {
        let config = WKWebViewConfiguration()
        config.preferences.setValue(true, forKey: "allowFileAccessFromFileURLs")

        webView = WKWebView(frame: NSRect(x: 0, y: 0, width: 1280, height: 860), configuration: config)
        webView.autoresizingMask = [.width, .height]
        webView.uiDelegate = self

        window = NSWindow(
            contentRect: NSRect(x: 0, y: 0, width: 1280, height: 860),
            styleMask: [.titled, .closable, .miniaturizable, .resizable],
            backing: .buffered, defer: false
        )
        window.title = "虚拟网总控台"
        window.contentView = NSView(frame: window.frame)
        window.contentView?.autoresizingMask = [.width, .height]
        window.contentView?.addSubview(webView)
        window.center()
        window.makeKeyAndOrderFront(nil)
        window.isReleasedWhenClosed = false

        buildMenu()

        // 优先拉起内嵌的 Go 本地服务（提供 /api/lan/scan 局域网扫描、本机服务器等）
        if !startShell() {
            // 兜底：直接加载 file:// 页面（局域网扫描不可用，其余功能正常）
            if let url = Bundle.main.url(forResource: "index", withExtension: "html") {
                webView.loadFileURL(url, allowingReadAccessTo: url.deletingLastPathComponent())
            } else {
                let alert = NSAlert()
                alert.messageText = "找不到控制台页面"
                alert.informativeText = "请把 index.html 放到 App 的 Contents/Resources 里。"
                alert.runModal()
            }
        }
        NSApp.activate(ignoringOtherApps: true)
    }

    // 启动内嵌 Go 外壳：它监听 127.0.0.1 随机端口，第一行 stdout 打印 URL
    private func startShell() -> Bool {
        guard let exe = Bundle.main.url(forResource: "vnet-shell", withExtension: nil) else { return false }
        let proc = Process()
        proc.executableURL = exe
        let p = Pipe()
        proc.standardOutput = p
        proc.standardError = p
        var env = ProcessInfo.processInfo.environment
        env["VNET_NO_OPEN"] = "1"
        env["VNET_PLATFORM"] = "mac"
        proc.environment = env
        do {
            try proc.run()
        } catch {
            return false
        }
        self.shellProc = proc
        self.pipe = p

        // 同步读取第一行 URL（子进程启动极快，最多等 3 秒）
        let handle = p.fileHandleForReading
        let deadline = Date().addingTimeInterval(3)
        var urlString = ""
        while Date() < deadline {
            let data = handle.availableData
            if data.isEmpty { break }
            if let line = String(data: data, encoding: .utf8) {
                urlString += line
                if let range = line.range(of: "http://127.0.0.1:") {
                    let rest = line[range.lowerBound...]
                    if let end = rest.range(of: " ") ?? rest.range(of: "\n") {
                        urlString = String(rest[..<end.lowerBound])
                    } else {
                        urlString = String(rest).trimmingCharacters(in: .whitespacesAndNewlines)
                    }
                    break
                }
            }
            usleep(50_000)
        }
        guard let u = URL(string: urlString), urlString.hasPrefix("http://127.0.0.1:") else {
            proc.terminate()
            return false
        }
        // 继续把 stdout 抽干，避免 pipe 缓冲满导致子进程阻塞
        DispatchQueue.global(qos: .utility).async { [weak self] in
            while true {
                let d = self?.pipe?.fileHandleForReading.availableData ?? Data()
                if d.isEmpty { break }
            }
        }
        webView.load(URLRequest(url: u))
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        if let p = shellProc, p.isRunning { p.terminate() }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }

    private func buildMenu() {
        let main = NSMenu()
        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "关于虚拟网总控台", action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        appMenu.addItem(NSMenuItem.separator())
        appMenu.addItem(withTitle: "退出", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appItem.submenu = appMenu
        main.addItem(appItem)

        let editItem = NSMenuItem()
        let editMenu = NSMenu()
        editMenu.addItem(withTitle: "复制", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        editMenu.addItem(withTitle: "粘贴", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        editMenu.addItem(withTitle: "全选", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editItem.submenu = editMenu
        main.addItem(editItem)
        NSApp.mainMenu = main
    }
}

extension AppDelegate: WKUIDelegate {
    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for navigationAction: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = navigationAction.request.url { NSWorkspace.shared.open(url) }
        return nil
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()
