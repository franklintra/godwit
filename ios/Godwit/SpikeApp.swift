import SwiftUI

@main
struct SpikeApp: App {
    @State private var text = "…"
    var body: some Scene {
        WindowGroup {
            Text(text).padding().task {
                let result = await Task.detached { spike() }.value
                print(result)
                fflush(stdout)
                text = result
            }
        }
    }
}

private func spike() -> String {
    let got = DispatchSemaphore(value: 0)
    let box = Box()
    EngineBridge.receive = { data in
        if let data { box.append(data) }
        if box.lines >= 3 { got.signal() }
    }
    do {
        let dir = URL.applicationSupportDirectory.appending(path: "Godwit")
        let t0 = Date()
        let token = try EngineBridge.shared.start(dataDir: dir, language: "fr", version: "spike")
        let opened = Date().timeIntervalSince(t0)
        for line in [
            #"{"jsonrpc":"2.0","id":1,"method":"hello","params":["\#(token)","ui","godwit-ios"]}"#,
            #"{"jsonrpc":"2.0","id":2,"method":"KeychainStatus","params":[]}"#,
            #"{"jsonrpc":"2.0","id":3,"method":"ListAccounts","params":[]}"#,
        ] { EngineBridge.shared.send(Data((line + "\n").utf8)) }
        let ok = got.wait(timeout: .now() + 20) == .success
        return "SPIKE \(ok ? "OK" : "TIMEOUT") opened=\(opened)s\n\(box.text)"
    } catch {
        return "SPIKE FAILED \(error)"
    }
}

private final class Box: @unchecked Sendable {
    private let lock = NSLock()
    private var data = Data()
    func append(_ d: Data) { lock.withLock { data.append(d) } }
    var lines: Int { lock.withLock { data.count(where: { $0 == 10 }) } }
    var text: String { lock.withLock { String(decoding: data, as: UTF8.self) } }
}
