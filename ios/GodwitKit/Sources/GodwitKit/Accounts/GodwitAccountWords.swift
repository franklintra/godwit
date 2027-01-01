import Foundation

/// How the Godwit account goes, in the user's words (ADR 0078).
public struct GodwitAccountWords: Equatable, Sendable {
    public enum Tone: Sendable { case fine, busy, trouble }

    public let tone: Tone
    public let title: String
    /// What the user can do about it, or when the server last answered.
    public let detail: String

    public init(_ account: Core.SyncAccount, now: Date = .now) {
        let last = account.lastSync.isZero ? "" : "Dernier échange \(ListText.ago(account.lastSync.date, now: now))."
        let n = account.pending
        let waits = n == 0 ? "" : n == 1 ? " Une modification attend ici." : " \(n) modifications attendent ici."
        switch account.problem {
        case "" where n > 0: (tone, title, detail) = (.busy, n == 1 ? "1 modification à envoyer" : "\(n) modifications à envoyer", last)
        case "" where last.isEmpty: (tone, title, detail) = (.busy, "Premier échange en cours", "Cela prend quelques instants.")
        case "": (tone, title, detail) = (.fine, "À jour", last)
        case "unreachable":
            let host = URLComponents(string: account.url)?.host ?? ""
            tone = .trouble
            title = "Serveur injoignable"
            detail = (ConnectionTrouble.isOnTailnet(host) ? "Vérifiez que Tailscale est activé." : "Vérifiez la connexion.") + waits
        case "revoked": (tone, title, detail) = (.trouble, "Cet appareil n'est plus dans le compte", "Il garde tout ce qu'il avait. Pour revenir, scannez le code d'un autre appareil.")
        case "full": (tone, title, detail) = (.trouble, "Serveur plein", "Libérez de la place sur votre serveur." + waits)
        case "damaged":
            (tone, title, detail) = (.trouble, "Données modifiées sur le serveur", "Ce n'est pas un de vos appareils qui l'a fait. Ils y remettent ce qu'ils ont. Si cela se répète, vérifiez votre serveur.")
        default: (tone, title, detail) = (.trouble, "Le serveur ne répond pas comme prévu", "Vérifiez que le compte Godwit fonctionne sur votre serveur." + waits)
        }
    }

    /// The symbol of a device, by its kind (core.SyncDevice.Kind).
    public static func symbol(kind: String) -> String {
        switch kind {
        case "mac": "macbook"
        case "windows": "pc"
        case "iphone": "iphone"
        case "ipad": "ipad"
        case "program": "gearshape.2"
        default: "desktopcomputer"
        }
    }

    public static func name(kind: String) -> String {
        switch kind {
        case "mac": "Mac"
        case "windows": "PC Windows"
        case "linux": "Ordinateur Linux"
        case "iphone": "iPhone"
        case "ipad": "iPad"
        case "program": "Programme"
        default: "Ordinateur"
        }
    }
}
