import UserNotifications
import WidgetKit

/// Turns the relay's sealed push into a mail: who, what and the start of the
/// text. Without the device's key the push stays "Nouveau message".
final class NotificationService: UNNotificationServiceExtension {
    private var deliver: ((UNNotificationContent) -> Void)?
    private var content = UNNotificationContent()

    override func didReceive(_ request: UNNotificationRequest, withContentHandler deliver: @escaping (UNNotificationContent) -> Void) {
        (self.deliver, content) = (deliver, request.content)
        if let mail = PushedMail(sealed: request.content.userInfo[MailNotification.sealed] as? String),
           let open = request.content.mutableCopy() as? UNMutableNotificationContent {
            fill(open, with: mail)
            content = open
        }
        deliver(content)
        self.deliver = nil
    }

    override func serviceExtensionTimeWillExpire() { deliver?(content) }

    private func fill(_ content: UNMutableNotificationContent, with mail: PushedMail) {
        let preferences = SharedStore.get(.preferences) ?? SharedPreferences()
        content.threadIdentifier = mail.conversation
        if preferences.showsContent {
            if !mail.sender.isEmpty { content.title = mail.sender }
            content.subtitle = mail.subject.isEmpty ? "(Sans objet)" : mail.subject
            content.body = mail.preview
        }
        let unread = count(mail)
        if preferences.showsBadge { content.badge = unread as NSNumber }
    }

    /// Adds the mail to what the app last counted, and to the widgets. The app
    /// writes the true values over these the next time it runs.
    private func count(_ mail: PushedMail) -> Int {
        let unread = SharedStore.get(.unread) ?? 0
        var inbox = InboxSnapshot.stored
        let new = InboxMail(
            link: appLink("message", id: mail.messageID), sender: mail.sender, subject: mail.subject,
            snippet: mail.snippet, date: mail.received, isUnread: true, account: mail.account)
        // The app has seen it already, or Apple brings the push a second time.
        let isKnown = inbox.mail.contains { $0.link == new.link || $0.subject == new.subject && abs($0.date.timeIntervalSince(new.date)) < 120 }
        guard !isKnown else { return max(unread, 1) }
        inbox.mail = Array(([new] + inbox.mail).prefix(InboxSnapshot.limit))
        SharedStore.set(unread + 1, .unread)
        SharedStore.set(inbox, .inbox)
        WidgetCenter.shared.reloadAllTimelines()
        return unread + 1
    }
}
