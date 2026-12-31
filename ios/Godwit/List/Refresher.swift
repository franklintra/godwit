/// Runs a read again after what changed. A call during a read makes one more
/// read after it: a burst of events costs two reads, and none is cut short.
@MainActor
final class Refresher {
    private var reading: Task<Void, Never>?
    private var again = false

    func run(_ read: @escaping @MainActor () async -> Void) async {
        if let reading { again = true; return await reading.value }
        let task = Task {
            repeat {
                again = false
                await read()
            } while again
            reading = nil
        }
        reading = task
        await task.value
    }
}
