import BackgroundTasks
import GodwitKit
import UIKit
import UserNotifications

/// An answer goes on while the app is away: iOS shows it as a task under way,
/// and a notification says when it is there, or when it waits for the user.
/// Without such a task (an older phone, too many of them) iOS gives about 30 s.
@MainActor
final class WitAway {
    static let shared = WitAway()
    /// In the notification's userInfo: the conversation's number.
    nonisolated static let key = "wit"
    /// With a name of its own for each run; also in BGTaskSchedulerPermittedIdentifiers (project.yml).
    private static let prefix = "org.tranie.godwit.wit."

    @MainActor private final class Run {
        let began = Date.now
        let awake = Awake()
        var task: BGContinuedProcessingTask?
        var clock: Task<Void, Never>?
        var isOver = false
    }
    private var runs: [ObjectIdentifier: Run] = [:]

    // MARK: A run

    /// From the user's tap: iOS takes such a task only while the app is on screen.
    func began(_ session: WitSession) {
        let key = ObjectIdentifier(session)
        guard runs[key] == nil else { return }
        let run = Run(), name = Self.prefix + UUID().uuidString
        runs[key] = run
        run.clock = Task { [weak session] in
            // Words can take a minute to come, and a task that does not move is ended.
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(2))
                run.task?.progress.completedUnitCount = Self.progress(since: run.began)
                if session == nil { finish(key, success: false) }
            }
        }
        guard UIApplication.shared.applicationState == .active else { return }
        let isTaken = BGTaskScheduler.shared.register(forTaskWithIdentifier: name, using: .main) { [weak session] task in
            nonisolated(unsafe) let task = task
            MainActor.assumeIsolated {
                guard let task = task as? BGContinuedProcessingTask, !run.isOver else { return task.setTaskCompleted(success: true) }
                run.task = task
                task.progress.totalUnitCount = 100
                task.progress.completedUnitCount = Self.progress(since: run.began)
                // The user stopped it there, or iOS has no more time for it: nothing says which.
                task.expirationHandler = { Task { @MainActor in
                    let awake = Awake() // finish ends the run's own
                    await session?.cut()
                    self.finish(key, success: false)
                    awake.end()
                } }
            }
        }
        guard isTaken else { return }
        // No word of the question: this shows on a locked screen.
        let request = BGContinuedProcessingTaskRequest(identifier: name, title: "Wit", subtitle: "Réponse en cours…")
        request.strategy = .fail
        try? BGTaskScheduler.shared.submit(request)
    }

    /// Near the end without ever being there: nobody knows how long an answer is.
    private static func progress(since began: Date) -> Int64 { Int64(95 * (1 - exp(began.timeIntervalSinceNow / 40))) + 1 }

    /// A run that goes on after the user decided has no start of its own.
    func progressed(_ session: WitSession) { if session.talk.isLive { began(session) } }

    func gaveUp(_ session: WitSession) { finish(ObjectIdentifier(session), success: false) }

    func ended(_ session: WitSession, _ signal: WitTalk.Signal) {
        let turn = session.talk.turns.last
        if UIApplication.shared.applicationState != .active, let id = session.id, turn?.isStopped != true {
            // The draft is where the user left it.
            if session.isWriting { notify(0, "Wit a terminé", "") } else { switch signal {
            case .waits: notify(id, "Wit attend votre accord", turn?.question ?? "")
            case .ended: notify(id, turn?.failed.isEmpty == false ? "Wit n'a pas pu répondre" : "Wit a répondu", turn?.question ?? "")
            } }
        }
        finish(ObjectIdentifier(session), success: turn?.failed.isEmpty != false)
    }

    private func finish(_ key: ObjectIdentifier, success: Bool) {
        guard let run = runs.removeValue(forKey: key) else { return }
        run.isOver = true
        run.clock?.cancel()
        run.task?.progress.completedUnitCount = 100
        run.task?.setTaskCompleted(success: success)
        run.task = nil
        run.awake.end()
    }

    // MARK: The notification

    private func notify(_ id: Int, _ title: String, _ question: String) {
        let content = UNMutableNotificationContent()
        content.title = title
        // As for mail: what it is about shows only if the user lets notifications say it.
        if AppModel.shared.settings.notifyPreview { content.body = question }
        content.sound = .default
        content.userInfo = [Self.key: id]
        content.threadIdentifier = "wit"
        UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: "wit.\(id)", content: content, trigger: nil))
    }

    /// Its conversation is on screen.
    func seen(_ id: Int) { UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: ["wit.\(id)"]) }

    /// The user tapped it; 0 leads nowhere but to the app.
    func open(_ id: Int) async {
        guard id != 0 else { return }
        await AppModel.shared.start()
        let router = Router.shared
        router.sheet = nil
        Wit.shared.open(id, router)
        Windows.shared.raise(router)
    }
}
