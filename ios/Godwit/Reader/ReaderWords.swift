import GodwitKit
import SwiftUI

/// The reader's sentences and dates, in French whatever the device's language.
enum ReaderWords {
    /// What happened and what to do, for an error of the engine.
    static func sentence(_ error: any Error) -> String {
        switch (error as? EngineError)?.code {
        case ErrorCode.tooLarge, ErrorCode.messageTooLarge: "Ce fichier est trop volumineux pour cet appareil."
        case ErrorCode.notOnServerYet: "Ce message n'est pas encore sur le serveur. Réessayez dans un instant."
        case ErrorCode.authFailed, ErrorCode.invalidGrant: "Le serveur a refusé la connexion. Vérifiez le compte dans les réglages."
        case ErrorCode.noUnsubscribe: "Ce message ne permet pas de se désabonner."
        case ErrorCode.unsubscribing: "La demande de désabonnement est déjà en cours."
        case ErrorCode.notServerDraft: "Ce message n'est pas un brouillon sur le serveur."
        case ErrorCode.simpleloginOff, ErrorCode.simpleloginAuth: "SimpleLogin ne répond pas à Godwit. Vérifiez la clé dans les réglages."
        case ErrorCode.closed: "Le courrier s'est arrêté. Fermez Godwit et ouvrez-le à nouveau."
        default: "Le serveur n'a pas répondu comme prévu. Vérifiez votre connexion, puis réessayez."
        }
    }

    static func unsubscribeFailure(_ r: Core.UnsubscribeResult) -> String {
        switch r.failure {
        case "status": "\(r.host) a refusé la demande de désabonnement (HTTP \(r.status))."
        case "redirect": "\(r.host) a demandé une redirection, que Godwit ne suit pas."
        case "timeout": "\(r.host) n'a pas répondu à temps."
        case "not_public": "\(r.host) n'est pas une adresse publique : rien n'a été envoyé."
        default: "Impossible de se connecter à \(r.host)."
        }
    }

    // MARK: Dates

    private static let french = Locale(identifier: "fr_FR")
    private static let calendar: Calendar = {
        var c = Calendar.autoupdatingCurrent
        c.locale = french
        return c
    }()

    private static func time(_ d: Date) -> String { d.formatted(Date.FormatStyle(locale: french).hour(.twoDigits(amPM: .omitted)).minute(.twoDigits)) }

    private static func day(_ d: Date) -> String? {
        if calendar.isDateInToday(d) { return nil }
        if calendar.isDateInYesterday(d) { return "Hier" }
        let days = calendar.dateComponents([.day], from: calendar.startOfDay(for: d), to: .now).day ?? 0
        if (2..<7).contains(days) { return d.formatted(Date.FormatStyle(locale: french).weekday(.wide)).capitalized }
        return d.formatted(Date.FormatStyle(date: .numeric, time: .omitted, locale: french))
    }

    /// A folded mail's: the time today, else the day.
    static func short(_ d: Date) -> String { day(d) ?? time(d) }
    /// An open mail's: with the time.
    static func long(_ d: Date) -> String { day(d).map { "\($0) à \(time(d))" } ?? time(d) }
    static func full(_ d: Date) -> String {
        d.formatted(Date.FormatStyle(locale: french).weekday(.wide).day().month(.wide).year().hour().minute())
    }

    static func size(_ bytes: Int) -> String { bytes.formatted(.byteCount(style: .file).locale(french)) }
    static func count(_ n: Int, _ one: String, _ many: String) -> String { "\(n) \(n < 2 ? one : many)" }

    // MARK: Links

    /// The address, its host in bold as the network has it (punycode), so that a
    /// look-alike letter shows.
    static func address(_ url: URL) -> AttributedString {
        if url.scheme?.lowercased() == "mailto" { return AttributedString(mailtoAddress(url)) }
        var out = AttributedString(url.absoluteString)
        if let host = url.host(percentEncoded: true), let range = out.range(of: host) { out[range].inlinePresentationIntent = .stronglyEmphasized }
        return out
    }

    static func mailtoAddress(_ url: URL) -> String {
        let to = url.absoluteString.dropFirst("mailto:".count).prefix { $0 != "?" }
        return String(to).removingPercentEncoding ?? String(to)
    }
}

/// What the sender checks say, as the desktop's badge has it (app/reader.go
/// secVisual, secExplanation), and when it shows.
struct ReaderVerdict {
    // core/mail SecurityStatus.
    static let verified = 1, certified = 2, review = 3, fraud = 4

    let icon: String
    let title: String
    let detail: String
    let color: Color
    /// It asks for care: it gets a line of its own, not only a badge.
    let warns: Bool

    /// The gravest first; a status this app does not know ranks lowest.
    static func rank(_ status: Int) -> Int { (0...fraud).contains(status) ? status + 1 : 0 }

    /// nil when there is nothing to show.
    init?(_ report: Core.SecurityReport, settings: Core.Settings) {
        switch report.reason {
        case "manual_safe":
            self.init("checkmark.circle.fill", "Vérifié manuellement", "Vous avez marqué ce message comme sûr.", .secondary, false)
            return
        case "manual_suspicious":
            self.init("exclamationmark.triangle.fill", "Marqué comme suspect", "Vous avez marqué ce message comme suspect.", .orange, true)
            return
        case "manual_warning":
            self.init("exclamationmark.octagon.fill", "Marqué comme menace", "Vous avez marqué ce message comme une menace ou une tentative d'hameçonnage.", .red, true)
            return
        default: break
        }
        switch report.status {
        case Self.certified where settings.verifiedBadge:
            self.init("checkmark.seal.fill", "Marque certifiée", "Cette marque est certifiée : son domaine est authentifié et son logo a un certificat.", .blue, false)
        case Self.verified where settings.verifiedBadge:
            self.init("checkmark.shield.fill", "Vérifié", "Le domaine de l'expéditeur est authentifié (DMARC ou DKIM).", .green, false)
        case Self.review where settings.securityWarnings:
            let known = !report.actualDomain.isEmpty && (report.dmarcPass || report.dkimPass)
            self.init("exclamationmark.triangle.fill", "Vérification recommandée",
                      known ? "Le domaine \(report.actualDomain) est authentifié, mais ce message a des anomalies."
                          : "Ce message a des caractéristiques inhabituelles. Vérifiez l'expéditeur avant d'agir.", .orange, true)
        case Self.fraud where settings.securityWarnings:
            // core/mail WarningKind.
            let why = switch report.warningKind {
            case 1: "Le nom affiché ne correspond pas au domaine réel."
            case 2: "Le nom affiché imite une autre adresse."
            case 3: "L'expéditeur n'a pas pu être authentifié."
            case 4: "L'analyse a classé ce message comme une fraude ou un hameçonnage."
            default: "L'expéditeur a des caractéristiques suspectes."
            }
            self.init("exclamationmark.octagon.fill", "Risque élevé de fraude", why, .red, true)
        default: return nil
        }
    }

    private init(_ icon: String, _ title: String, _ detail: String, _ color: Color, _ warns: Bool) {
        (self.icon, self.title, self.detail, self.color, self.warns) = (icon, title, detail, color, warns)
    }
}
