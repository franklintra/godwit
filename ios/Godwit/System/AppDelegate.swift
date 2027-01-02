import UIKit
import UserNotifications

/// What SwiftUI has no scene event for: the launch, the push token and the notifications.
final class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    func application(_ application: UIApplication, didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        // Before the end of the launch, or iOS drops the action that started the app.
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        center.setNotificationCategories([.mail])
        SystemServices.shared.launched()
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) {
        PushRegistration.shared.took(token: token)
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: any Error) {
        PushRegistration.shared.refused(error)
    }

    /// A push with content-available: the mail is there before the user looks.
    func application(_ application: UIApplication, didReceiveRemoteNotification info: [AnyHashable: Any]) async -> UIBackgroundFetchResult {
        await BackgroundRefresh.run()
        return .newData
    }

    /// The app is on screen and its list shows the mail: no banner and no sound on top.
    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification,
        withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        let content = notification.request.content
        guard let sealed = content.userInfo[MailNotification.sealed] as? String else { return done([.banner, .list, .sound]) }
        done([.list])
        Task { @MainActor in await SystemServices.shared.arrived(PushedMail(sealed: sealed)) }
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
        withCompletionHandler done: @escaping () -> Void
    ) {
        let info = response.notification.request.content.userInfo
        let sealed = info[MailNotification.sealed] as? String
        let job = (info[MailNotification.job] as? String).flatMap(UUID.init)
        let thread = info[MailNotification.thread] as? Int
        let wit = info[WitAway.key] as? Int
        let draft = info[MailNotification.draft] as? Int
        let action = response.actionIdentifier
        let text = (response as? UNTextInputNotificationResponse)?.userText
        // iOS calls this on the main thread, and wants its answer there.
        nonisolated(unsafe) let done = done
        Task { @MainActor in
            if let job {
                if action == UNNotificationDefaultActionIdentifier { await MailJobs.shared.open(job) }
            } else if let wit {
                if action == UNNotificationDefaultActionIdentifier { await WitAway.shared.open(wit) }
            } else if let thread {
                if action == UNNotificationDefaultActionIdentifier { await SystemServices.shared.open(thread: thread) }
            } else if let draft {
                if action == UNNotificationDefaultActionIdentifier { await SystemServices.shared.open(draft: draft) }
            } else {
                await SystemServices.shared.answered(action, text: text, mail: PushedMail(sealed: sealed))
            }
            done()
        }
    }
}

extension UNNotificationCategory {
    /// The actions of a push. Answering in the user's name needs the phone unlocked; sorting does not.
    static var mail: UNNotificationCategory {
        UNNotificationCategory(
            identifier: MailNotification.category,
            actions: [
                UNTextInputNotificationAction(
                    identifier: MailNotification.reply, title: "Répondre", options: [.authenticationRequired],
                    icon: .init(systemImageName: "arrowshape.turn.up.left"),
                    textInputButtonTitle: "Envoyer", textInputPlaceholder: "Votre réponse"),
                UNNotificationAction(
                    identifier: MailNotification.read, title: "Marquer comme lu", options: [],
                    icon: .init(systemImageName: "envelope.open")),
                UNNotificationAction(
                    identifier: MailNotification.archive, title: "Archiver", options: [],
                    icon: .init(systemImageName: "archivebox")),
            ],
            intentIdentifiers: [], hiddenPreviewsBodyPlaceholder: "Nouveau message", options: [])
    }
}
