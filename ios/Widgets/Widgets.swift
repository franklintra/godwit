import AppIntents
import SwiftUI
import WidgetKit

@main
struct GodwitWidgets: WidgetBundle {
    var body: some Widget {
        InboxWidget()
        UnreadWidget()
        NewMailControl()
    }
}

struct InboxEntry: TimelineEntry {
    var date: Date
    var unread: Int
    var mail: [InboxMail]
    var marks: AccountMarks = [:]

    static func now(_ date: Date = .now) -> InboxEntry {
        InboxEntry(date: date, unread: SharedStore.get(.unread) ?? 0, mail: InboxSnapshot.stored.mail, marks: SharedStore.get(.marks) ?? [:])
    }
}

/// Shows what the app and the notifications last wrote; both reload it.
struct InboxProvider: TimelineProvider {
    func placeholder(in context: Context) -> InboxEntry {
        let line = InboxMail(link: appLink("inbox"), sender: "Expéditeur", subject: "Objet du message", snippet: "Début du message", date: .now, isUnread: true)
        return InboxEntry(date: .now, unread: 3, mail: (0..<InboxSnapshot.limit).map {
            var mail = line
            mail.link = appLink("thread", id: String($0))
            return mail
        })
    }

    func getSnapshot(in context: Context, completion: @escaping (InboxEntry) -> Void) { completion(.now()) }

    /// A second entry at midnight, when "10:42" becomes a date.
    func getTimeline(in context: Context, completion: @escaping (Timeline<InboxEntry>) -> Void) {
        let midnight = Calendar.current.startOfDay(for: .now.addingTimeInterval(24 * 3600))
        completion(Timeline(entries: [.now(), .now(midnight)], policy: .after(midnight)))
    }
}

struct InboxWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: SharedNames.widgetKind, provider: InboxProvider()) { entry in
            InboxWidgetView(entry: entry).containerBackground(.background, for: .widget)
        }
        .configurationDisplayName("Boîte de réception")
        .description("Les messages non lus et les plus récents.")
        .supportedFamilies([.systemSmall, .systemMedium, .systemLarge])
    }
}

struct InboxWidgetView: View {
    @Environment(\.widgetFamily) private var family
    let entry: InboxEntry

    var body: some View {
        if family == .systemSmall {
            VStack(alignment: .leading, spacing: 4) {
                Image(systemName: "tray.fill").font(.title2).foregroundStyle(.tint).widgetAccentable()
                Spacer()
                Text(entry.unread, format: .number).font(.system(.largeTitle, design: .rounded, weight: .semibold))
                    .minimumScaleFactor(0.5).lineLimit(1).contentTransition(.numericText())
                Text(entry.unread > 1 ? "messages non lus" : "message non lu").font(.subheadline).foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
            .accessibilityElement(children: .combine)
            .widgetURL(appLink("inbox"))
        } else {
            VStack(alignment: .leading, spacing: family == .systemMedium ? 6 : 10) {
                HStack {
                    Link(destination: appLink("inbox")) {
                        Label("Boîte de réception", systemImage: "tray.fill").font(.subheadline.weight(.semibold)).foregroundStyle(.tint).widgetAccentable()
                    }
                    Spacer()
                    if entry.unread > 0 {
                        Text(entry.unread, format: .number).font(.subheadline.weight(.semibold)).foregroundStyle(.secondary)
                            .accessibilityLabel("\(entry.unread) non lus")
                    }
                    Link(destination: appLink("compose")) { Image(systemName: "square.and.pencil").foregroundStyle(.tint) }
                        .accessibilityLabel("Nouveau message")
                }
                if entry.mail.isEmpty {
                    Text("Aucun message").foregroundStyle(.secondary).frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ForEach(entry.mail.prefix(family == .systemMedium ? 2 : 6)) { mail in
                        Link(destination: mail.link) { MailLine(mail: mail, mark: mail.account.flatMap { entry.marks[$0.lowercased()] }, now: entry.date) }
                    }
                    Spacer(minLength: 0)
                }
            }
        }
    }
}

struct MailLine: View {
    let mail: InboxMail
    /// The picture of its account, when there are several.
    let mark: Data?
    let now: Date

    var body: some View {
        HStack(alignment: .top, spacing: 6) {
            Circle().fill(.tint).frame(width: 8, height: 8).padding(.top, 5).opacity(mail.isUnread ? 1 : 0).widgetAccentable()
                .accessibilityLabel("Non lu").accessibilityHidden(!mail.isUnread)
            VStack(alignment: .leading, spacing: 1) {
                HStack(alignment: .firstTextBaseline) {
                    Text(verbatim: mail.sender).font(.subheadline.weight(mail.isUnread ? .semibold : .regular)).lineLimit(1)
                    Spacer(minLength: 4)
                    Text(verbatim: when).font(.caption).foregroundStyle(.secondary)
                }
                HStack(spacing: 4) {
                    Text(verbatim: mail.subject.isEmpty ? "(Sans objet)" : mail.subject).font(.footnote).foregroundStyle(.secondary).lineLimit(1)
                    Spacer(minLength: 4)
                    if let mark = mark.flatMap(UIImage.init(data:)) {
                        Image(uiImage: mark).resizable().widgetAccentedRenderingMode(.desaturated).frame(width: 14, height: 14).accessibilityHidden(true)
                    }
                }
            }
        }
        .privacySensitive()
        .accessibilityElement(children: .combine)
    }

    private var when: String {
        Calendar.current.isDate(mail.date, inSameDayAs: now)
            ? mail.date.formatted(date: .omitted, time: .shortened)
            : mail.date.formatted(.dateTime.day().month(.abbreviated))
    }
}

/// The lock screen.
struct UnreadWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: SharedNames.countKind, provider: InboxProvider()) { entry in
            UnreadWidgetView(entry: entry).containerBackground(.clear, for: .widget)
        }
        .configurationDisplayName("Messages non lus")
        .description("Le nombre de messages non lus et le plus récent.")
        .supportedFamilies([.accessoryCircular, .accessoryRectangular])
    }
}

struct UnreadWidgetView: View {
    @Environment(\.widgetFamily) private var family
    let entry: InboxEntry

    var body: some View {
        if family == .accessoryCircular {
            ZStack {
                AccessoryWidgetBackground()
                VStack(spacing: 0) {
                    Image(systemName: "envelope.fill").font(.caption)
                    Text(entry.unread, format: .number).font(.system(.title2, design: .rounded, weight: .semibold)).minimumScaleFactor(0.5).lineLimit(1)
                }
                .padding(4)
            }
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("Messages non lus : \(entry.unread)")
            .widgetURL(appLink("inbox"))
        } else {
            VStack(alignment: .leading, spacing: 1) {
                Label(entry.unread == 0 ? "Tout est lu" : "\(entry.unread) non lu\(entry.unread > 1 ? "s" : "")", systemImage: "envelope.fill")
                    .font(.headline).widgetAccentable()
                if let mail = entry.mail.first {
                    Text(verbatim: mail.sender).lineLimit(1).privacySensitive()
                    Text(verbatim: mail.subject).foregroundStyle(.secondary).lineLimit(1).privacySensitive()
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .accessibilityElement(children: .combine)
            .widgetURL(entry.mail.first?.link ?? appLink("inbox"))
        }
    }
}

struct NewMailControl: ControlWidget {
    var body: some ControlWidgetConfiguration {
        StaticControlConfiguration(kind: SharedNames.composeKind) {
            ControlWidgetButton(action: NewMailIntent()) { Label("Nouveau message", systemImage: "square.and.pencil") }
        }
        .displayName("Nouveau message")
        .description("Écrit un mail dans Godwit.")
    }
}
