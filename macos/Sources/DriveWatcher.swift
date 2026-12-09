import CoreServices
import Foundation

final class DriveWatcher {
    var kick: (String) -> Void = { _ in }

    private var stream: FSEventStreamRef?
    private var watched: [String: String] = [:]
    private var roots: [(id: String, path: String)] = [] // realpath'd, FSEvents reports /private/tmp, not /tmp
    private var pending: [String: DispatchWorkItem] = [:]

    func watch(_ drives: [Drive]) {
        let next = Dictionary(drives.map { ($0.id, $0.local) }, uniquingKeysWith: { a, _ in a })
        guard next != watched else { return }
        watched = next
        roots = next.map { (id: $0.key, path: Self.realpath($0.value)) }
        restart()
    }

    private func restart() {
        if let stream {
            FSEventStreamStop(stream)
            FSEventStreamInvalidate(stream)
            FSEventStreamRelease(stream)
            self.stream = nil
        }
        guard !roots.isEmpty else { return }
        var ctx = FSEventStreamContext(version: 0, info: Unmanaged.passUnretained(self).toOpaque(),
                                       retain: nil, release: nil, copyDescription: nil)
        let callback: FSEventStreamCallback = { _, info, count, paths, _, _ in
            let me = Unmanaged<DriveWatcher>.fromOpaque(info!).takeUnretainedValue()
            let list = unsafeBitCast(paths, to: NSArray.self) as? [String] ?? []
            me.changed(list.prefix(count))
        }
        let flags = FSEventStreamCreateFlags(kFSEventStreamCreateFlagUseCFTypes | kFSEventStreamCreateFlagFileEvents)
        guard let s = FSEventStreamCreate(nil, callback, &ctx, roots.map(\.path) as CFArray,
                                          FSEventStreamEventId(kFSEventStreamEventIdSinceNow), 0.1, flags)
        else { return }
        FSEventStreamSetDispatchQueue(s, .main)
        FSEventStreamStart(s)
        stream = s
    }

    private func changed(_ paths: ArraySlice<String>) {
        var hit = Set<String>()
        for path in paths {
            guard let root = roots.first(where: { path == $0.path || path.hasPrefix($0.path + "/") }) else { continue }
            if path.dropFirst(root.path.count).split(separator: "/").contains(".tailbox") { continue }
            hit.insert(root.id)
        }
        for id in hit {
            pending[id]?.cancel()
            let work = DispatchWorkItem { [weak self] in
                self?.pending[id] = nil
                self?.kick(id)
            }
            pending[id] = work
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.3, execute: work)
        }
    }

    private static func realpath(_ path: String) -> String {
        guard let r = Darwin.realpath(path, nil) else { return path }
        defer { free(r) }
        return String(cString: r)
    }
}
