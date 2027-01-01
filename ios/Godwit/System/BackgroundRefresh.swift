import BackgroundTasks
import GodwitKit

/// New mail while the app is closed, when iOS allows it, and what the user's
/// other devices changed: the badge, the widgets and the start of the app are
/// then up to date without a push.
enum BackgroundRefresh {
    /// Also in BGTaskSchedulerPermittedIdentifiers (project.yml).
    static let id = "org.tranie.godwit.refresh"

    /// iOS chooses the time from how the app is used; this is the earliest.
    static func schedule(after wait: TimeInterval = 15 * 60) {
        let request = BGAppRefreshTaskRequest(identifier: id)
        request.earliestBeginDate = .now + wait
        try? BGTaskScheduler.shared.submit(request)
    }

    /// iOS gives about 30 s, then cancels the task this runs in.
    @MainActor static func run() async {
        schedule()
        let model = AppModel.shared, system = SystemServices.shared
        await model.start()
        guard model.state == .ready else { return }
        await within(.seconds(20)) {
            // Side by side: a mail server that is slow does not keep a prepared draft from being announced.
            let account = Task { await GodwitAccount.shared.round() }
            await system.sync(model.accounts)
            await account.value
        }
        await system.publish()
        await PushRegistration.shared.refresh(model: model)
        await MailJobs.shared.resume()
    }
}
