import Foundation
import GodwitKit

/// What the engine's errors mean to the user: its own texts are English.
enum EngineMessage {
    /// "" for a cancellation, which the user asked for.
    static func text(_ error: any Error) -> String {
        if error is CancellationError { return "" }
        guard let error = error as? EngineError else { return error.localizedDescription }
        if error.is(ErrorCode.canceled) { return "" }
        if let report = checkReport(error), let step = report.steps.first(where: { !$0.ok && !$0.skipped }) {
            return "\(name(of: step)) : \(reason(step)). \(advice(step))"
        }
        if error.code == "simplelogin_error", case .object(let detail) = error.detail, case .string(let words)? = detail["Message"], !words.isEmpty {
            return "SimpleLogin a répondu : \(words)"
        }
        let archive = ArchiveTrouble(error)
        if archive != .other { return archive.text }
        for code in [error.code, error.cause] { if let text = texts[code] { return text } }
        return plain(error.message)
    }

    /// A message with no code: an account's failure in a transfer.
    static func plain(_ message: String) -> String {
        let low = message.lowercased()
        func says(_ words: String...) -> Bool { words.contains(where: low.contains) }
        for (role, name) in [("archive", "Archives"), ("junk", "Indésirables"), ("trash", "Corbeille"), ("inbox", "Boîte de réception")]
        where says("the account has no \(role) folder") { return "Ce compte n'a pas de dossier « \(name) »." }
        if low.hasPrefix("unsupported") { return "Le serveur de ce compte ne le permet pas." }
        if says("already an account") { return texts[ErrorCode.accountExists]! }
        if says("authentication failed", "auth_failed", "invalid credentials") { return texts[ErrorCode.authFailed]! }
        if says("no such host", "connection refused", "timeout", "timed out", "deadline exceeded", "no route to host", "network is unreachable", "unreachable") {
            return "Le serveur est injoignable. Vérifiez votre connexion, puis réessayez."
        }
        if says("certificate", "tls:") { return "La connexion chiffrée au serveur a échoué. Vérifiez son adresse et son port." }
        return "Une erreur s'est produite : \(message)"
    }

    private static let texts: [String: String] = [
        ErrorCode.closed: "Le moteur de Godwit s'est arrêté. Fermez l'app, puis rouvrez-la.",
        ErrorCode.deadline: "Le serveur met trop de temps à répondre. Réessayez dans un instant.",
        ErrorCode.keychainUnavailable: "Le trousseau est indisponible. Déverrouillez l'appareil, puis réessayez.",
        ErrorCode.secretNotFound: "Le mot de passe de ce compte n'est plus dans le trousseau. Reconnectez-vous.",
        ErrorCode.accountExists: "Cette adresse est déjà ajoutée. Pour vous reconnecter, ouvrez-la dans Réglages › Comptes.",
        ErrorCode.accountNotFound: "Ce compte n'existe plus.",
        ErrorCode.wrongAccount: "Vous vous êtes connecté avec une autre adresse. Recommencez avec celle de ce compte.",
        ErrorCode.providerMismatch: "Vous vous êtes connecté chez un autre fournisseur.",
        ErrorCode.authFailed: "Le serveur a refusé la connexion. Vérifiez le mot de passe.",
        ErrorCode.oauthNotConfigured: "Ce fournisseur ne propose pas la connexion par le navigateur ici.",
        ErrorCode.flowExpired: "La connexion a pris trop de temps. Recommencez.",
        ErrorCode.unknownFlow: "La connexion a expiré. Recommencez.",
        ErrorCode.invalidGrant: "L'autorisation n'est plus valable. Reconnectez-vous.",
        ErrorCode.accessDenied: "Vous n'avez pas autorisé Godwit chez votre fournisseur.",
        ErrorCode.scopeMissing: "Godwit n'a pas reçu l'accès à vos e-mails. Recommencez et acceptez tous les accès demandés.",
        ErrorCode.redirectPortBusy: "Une autre connexion est en cours. Réessayez dans un instant.",
        ErrorCode.receiveOnly: "Ce compte ne fait que recevoir.",
        ErrorCode.accountIcon: "L'icône doit être une image de 5 Mo au maximum.",
        ErrorCode.labelExists: "Une étiquette porte déjà ce nom.",
        ErrorCode.signatureName: "Le nom d'une signature a de 1 à 64 caractères.",
        ErrorCode.signatureNotFound: "Cette signature n'existe plus.",
        ErrorCode.invalidView: "Impossible d'enregistrer cette vue.",
        ErrorCode.purgeTooLate: "Trop tard : le message est déjà supprimé définitivement.",
        ErrorCode.invalidState: "Trop tard : cela a changé entre-temps.",
        ErrorCode.syncAccountOff: "Cet appareil n'est dans aucun compte Godwit.",
        ErrorCode.syncAccountOn: "Cet appareil est déjà dans un compte Godwit. Quittez-le d'abord.",
        ErrorCode.syncAccountAddress: "L'adresse doit commencer par https://.",
        ErrorCode.syncAccountKey: "Cette clé est fausse, déjà utilisée ou expirée. Créez-en une autre.",
        ErrorCode.syncAccountKeys: "Ce compte a déjà des appareils. Créez la clé sur l'un d'eux.",
        ErrorCode.syncAccountRevoked: "Cet appareil n'est plus dans le compte Godwit. Scannez le code d'un autre appareil pour y revenir.",
        ErrorCode.syncAccountUnreachable: "Le compte Godwit ne répond pas. Vérifiez la connexion et Tailscale, puis réessayez.",
        ErrorCode.syncAccountServer: "Aucun compte Godwit ne répond à cette adresse.",
        ErrorCode.syncAccountFull: "Votre serveur n'a plus de place pour le compte Godwit.",
        ErrorCode.draftElsewhere: "Un autre appareil envoie ce brouillon. Ouvrez-le et reprenez-le pour le modifier ici.",
        ErrorCode.peer: "Ce Godwit est celui d'un programme. Seuls vos appareils envoient des messages.",
        ErrorCode.peerOnly: "Seul le Godwit d'un programme peut faire cela.",
        ErrorCode.archiveMessageId: "L'archive ne sait pas encore retrouver ce message. Mettez-la à jour sur votre serveur.",
        ErrorCode.staleDraft: "Ce brouillon est en cours d'envoi, ou il a changé ailleurs.",
        ErrorCode.simpleloginAliasNotFound: "Cette adresse n'existe plus chez SimpleLogin.",
        ErrorCode.simpleloginMailbox: "SimpleLogin ne connaît pas cette boîte. Actualisez la liste, puis réessayez.",
        ErrorCode.simpleloginOff: "Il faut une clé d'API pour activer SimpleLogin.",
        ErrorCode.simpleloginAuth: "SimpleLogin a refusé la clé d'API. Vérifiez-la, ou créez-en une autre.",
        ErrorCode.snoozePast: "Cette heure est déjà passée. Choisissez-en une autre.",
        ErrorCode.snoozeNothing: "Seul un message de la boîte de réception peut être mis en attente.",
        ErrorCode.snoozeUnsupported: "Ce compte ne permet pas de mettre un message en attente.",
        ErrorCode.snoozeRefused: "Le serveur a refusé de mettre ce message en attente. Il n'a pas bougé.",
        ErrorCode.snoozeOffline: "La première mise en attente d'un compte demande une connexion à son serveur. Réessayez une fois en ligne.",
        ErrorCode.snoozeNoId: "Ce message n'a pas d'identifiant : vos autres appareils ne le retrouveraient pas. Il ne peut pas être mis en attente.",
        ErrorCode.invitationNone: "Ce message ne contient pas d'invitation lisible.",
        ErrorCode.invitationClosed: "Il n'est plus possible de répondre à cette invitation.",
        ErrorCode.invitationUnconfirmed: "Vérifiez à quelle adresse part votre réponse, puis confirmez.",
        ErrorCode.simpleloginBaseUrl: "L'adresse doit commencer par https:// et ne contenir aucun chemin.",
    ]

    // MARK: The check of an account

    static func checkReport(_ error: any Error) -> Core.CheckReport? {
        guard let error = error as? EngineError, error.code == "check_failed" else { return nil }
        return try? error.detail.decode(Core.CheckReport.self)
    }

    static func name(of step: Core.CheckStep) -> String {
        switch step.name {
        case "settings": "Réglages du compte"
        case "imap": "Réception (IMAP)"
        case "pop3": "Réception (POP3)"
        case "smtp": "Envoi (SMTP)"
        case "graph": "Microsoft Graph"
        case "jmap": "JMAP"
        case "jmap_send": "Envoi (JMAP)"
        case "ews": "Exchange"
        case "gmailapi": "Gmail"
        default: step.name.uppercased()
        }
    }

    static func reason(_ step: Core.CheckStep) -> String {
        switch step.kind {
        case .failureAuth: "identifiants refusés"
        case .failureDNS: "serveur introuvable"
        case .failureConnect: "serveur injoignable"
        case .failureTimeout: "le serveur ne répond pas"
        case .failureTLS: "la connexion chiffrée a échoué"
        case .failureProtocol: "réponse du serveur incomprise"
        case .failureProxyUnreachable, .failureProxyRefused, .failureProxyAuth: "le proxy bloque la connexion"
        default: invalid(step.detail)
        }
    }

    static func advice(_ step: Core.CheckStep) -> String {
        switch step.kind {
        case .failureAuth: "Vérifiez le mot de passe. Beaucoup de fournisseurs demandent un mot de passe d'application."
        case .failureDNS, .failureProtocol: "Vérifiez l'adresse du serveur."
        case .failureConnect, .failureTimeout: "Vérifiez votre connexion, l'adresse du serveur et son port."
        case .failureTLS: "Vérifiez le port et le chiffrement."
        case .failureProxyUnreachable, .failureProxyRefused, .failureProxyAuth: "Vérifiez les réglages du proxy."
        default: "Corrigez les informations, puis réessayez."
        }
    }

    /// The settings step: what the engine refused before any connection.
    private static func invalid(_ detail: String) -> String {
        let low = detail.lowercased()
        if low.contains("different account") { return "vous vous êtes connecté avec une autre adresse" }
        if low.contains("different provider") { return "vous vous êtes connecté chez un autre fournisseur" }
        if low.contains("no such sign-in flow") { return "la connexion par le navigateur a expiré" }
        if low.contains("email address") { return "l'adresse e-mail est incomplète" }
        if low.contains("host is required") { return "il manque l'adresse d'un serveur" }
        if low.contains("port") { return "un port n'est pas valable" }
        if low.contains("password is required") { return "il manque le mot de passe" }
        if low.contains("plaintext") { return "ce serveur doit utiliser une connexion chiffrée" }
        return "ces informations ne conviennent pas"
    }
}
