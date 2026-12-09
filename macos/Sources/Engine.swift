import Foundation

final class Engine {
    enum Event {
        case ready(URL)
        case exited(log: String)
    }

    var onEvent: (Event) -> Void = { _ in }
    private(set) var origin: URL?
    private(set) var token: String?

    private var process: Process?
    private var stdin: FileHandle?
    private var exited = DispatchSemaphore(value: 0)
    private var stopping = false
    private var tail: [String] = []
    private let log: FileHandle?

    static let logURL = FileManager.default.homeDirectoryForCurrentUser
        .appendingPathComponent("Library/Logs/TailBox/engine.log")

    init() {
        let fm = FileManager.default
        try? fm.createDirectory(at: Self.logURL.deletingLastPathComponent(), withIntermediateDirectories: true)
        if let size = (try? fm.attributesOfItem(atPath: Self.logURL.path))?[.size] as? Int, size > 5_000_000 {
            let old = Self.logURL.appendingPathExtension("1")
            try? fm.removeItem(at: old)
            try? fm.moveItem(at: Self.logURL, to: old)
        }
        if !fm.fileExists(atPath: Self.logURL.path) { fm.createFile(atPath: Self.logURL.path, contents: nil) }
        log = try? FileHandle(forWritingTo: Self.logURL)
        log?.seekToEndOfFile()
    }

    func start() {
        origin = nil
        token = nil
        tail = []
        stopping = false
        exited = DispatchSemaphore(value: 0)
        write("=== TailBox \(Bundle.main.version) engine start \(ISO8601DateFormatter().string(from: Date())) ===")

        let p = Process()
        p.executableURL = Bundle.main.resourceURL!.appendingPathComponent("tailbox")
        p.arguments = ["app", "--listen", "127.0.0.1:0"]
        // Launched from Finder the PATH is /usr/bin:/bin:/usr/sbin:/sbin, which misses Homebrew's tailscale.
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = (env["PATH"] ?? "/usr/bin:/bin:/usr/sbin:/sbin") + ":/usr/local/bin:/opt/homebrew/bin"
        p.environment = env

        let inPipe = Pipe(), outPipe = Pipe(), errPipe = Pipe()
        p.standardInput = inPipe
        p.standardOutput = outPipe
        p.standardError = errPipe
        readLines(outPipe.fileHandleForReading) { [weak self] line in self?.stdoutLine(line) }
        readLines(errPipe.fileHandleForReading) { [weak self] line in self?.write(line) }

        let done = exited
        p.terminationHandler = { [weak self] proc in
            done.signal()
            DispatchQueue.main.async { self?.terminated(proc) }
        }
        do {
            try p.run()
        } catch {
            write("엔진 실행 실패: \(error.localizedDescription)")
            onEvent(.exited(log: tail.joined(separator: "\n")))
            return
        }
        process = p
        stdin = inPipe.fileHandleForWriting

        DispatchQueue.main.asyncAfter(deadline: .now() + 20) { [weak self] in
            guard let self, self.process === p, self.origin == nil, p.isRunning else { return }
            self.write("엔진이 20초 안에 준비되지 않았습니다.")
            p.terminate()
        }
    }

    func stop() {
        guard let p = process, p.isRunning else { return }
        stopping = true
        try? stdin?.close()
        if exited.wait(timeout: .now() + 3) == .timedOut {
            p.terminate()
            if exited.wait(timeout: .now() + 1) == .timedOut { kill(p.processIdentifier, SIGKILL) }
        }
    }

    private func stdoutLine(_ line: String) {
        let prefix = "TAILBOX_READY "
        guard origin == nil, line.hasPrefix(prefix),
              let url = URL(string: String(line.dropFirst(prefix.count)).trimmingCharacters(in: .whitespaces)),
              let comps = URLComponents(url: url, resolvingAgainstBaseURL: false),
              let t = comps.queryItems?.first(where: { $0.name == "t" })?.value,
              let host = comps.host, let port = comps.port
        else { return write(line) }
        token = t
        origin = URL(string: "http://\(host):\(port)")
        onEvent(.ready(url))
    }

    private func terminated(_ p: Process) {
        guard p === process else { return }
        let how = p.terminationReason == .uncaughtSignal ? "signal" : "exit code"
        write("=== engine exited, \(how) \(p.terminationStatus) ===")
        process = nil
        origin = nil
        if !stopping { onEvent(.exited(log: tail.joined(separator: "\n"))) }
    }

    private func write(_ line: String) {
        tail.append(line)
        if tail.count > 15 { tail.removeFirst(tail.count - 15) }
        log?.write(Data((line + "\n").utf8))
    }

    private func readLines(_ fh: FileHandle, _ each: @escaping (String) -> Void) {
        var buffer = Data()
        fh.readabilityHandler = { fh in
            let chunk = fh.availableData
            if chunk.isEmpty { fh.readabilityHandler = nil }
            buffer.append(chunk)
            var lines: [String] = []
            while let nl = buffer.firstIndex(of: 0x0A) {
                lines.append(String(decoding: buffer[buffer.startIndex..<nl], as: UTF8.self))
                buffer.removeSubrange(buffer.startIndex...nl)
            }
            if chunk.isEmpty, !buffer.isEmpty {
                lines.append(String(decoding: buffer, as: UTF8.self))
                buffer.removeAll()
            }
            if !lines.isEmpty { DispatchQueue.main.async { lines.forEach(each) } }
        }
    }


    func status(_ done: @escaping (Status?) -> Void) {
        request("GET", "/api/status") { data in
            done(data.flatMap { try? JSONDecoder().decode(Status.self, from: $0) })
        }
    }

    func request(_ method: String, _ path: String, json: [String: Any]? = nil, done: ((Data?) -> Void)? = nil) {
        guard let origin, let token, let url = URL(string: path, relativeTo: origin) else {
            done?(nil)
            return
        }
        var req = URLRequest(url: url, timeoutInterval: 5)
        req.httpMethod = method
        req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        if let json {
            req.httpBody = try? JSONSerialization.data(withJSONObject: json)
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        URLSession.shared.dataTask(with: req) { data, resp, _ in
            let ok = (resp as? HTTPURLResponse).map { (200..<300).contains($0.statusCode) } ?? false
            DispatchQueue.main.async { done?(ok ? data : nil) }
        }.resume()
    }
}

struct Status: Decodable {
    let drives: [Drive]
}

struct Drive: Decodable {
    let id: String
    let name: String
    let local: String
    let state: State

    enum State: String, Decodable {
        case connecting, syncing, idle, paused, error, needs_attention

        init(from decoder: Decoder) throws {
            self = State(rawValue: try decoder.singleValueContainer().decode(String.self)) ?? .error
        }
    }
}

enum Overall {
    case idle, syncing, attention

    init(_ status: Status?) {
        guard let drives = status?.drives else { self = .attention; return }
        if drives.contains(where: { $0.state == .error || $0.state == .needs_attention }) {
            self = .attention
        } else if drives.contains(where: { $0.state == .syncing || $0.state == .connecting }) {
            self = .syncing
        } else {
            self = .idle
        }
    }
}

extension Bundle {
    var version: String { infoDictionary?["CFBundleShortVersionString"] as? String ?? "dev" }
}
