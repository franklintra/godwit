import Foundation

/// Why an account cannot connect, in the user's words.
public enum ConnectionTrouble {
    /// kind is core/conn's FailureKind: dns, connect, timeout, tls, auth, protocol, proxy_…
    public static func reason(kind: String, host: String) -> String {
        switch kind {
        case "dns", "connect", "timeout":
            if isOnTailnet(host) { return "Serveur injoignable. Tailscale est-il activé ?" }
            return switch kind {
            case "dns": "Serveur introuvable. Vérifiez la connexion."
            case "timeout": "Le serveur ne répond pas."
            default: "Serveur injoignable. Vérifiez la connexion."
            }
        case "tls": return "Le certificat du serveur n'est pas valable."
        case "auth": return "Le serveur a refusé la connexion."
        case "proxy_unreachable", "proxy_refused", "proxy_auth": return "Le proxy bloque la connexion."
        default: return "La synchronisation a échoué."
        }
    }

    /// The user's own servers answer only inside their Tailscale network: a
    /// name under ts.net, or an address of 100.64.0.0/10.
    static func isOnTailnet(_ host: String) -> Bool {
        let host = host.lowercased()
        if host.hasSuffix(".ts.net") || host.hasSuffix(".ts.net.") { return true }
        let parts = host.split(separator: ".", omittingEmptySubsequences: false).map { UInt8($0) }
        guard parts.count == 4, !parts.contains(nil), parts[0] == 100, let second = parts[1] else { return false }
        return (64...127).contains(second)
    }
}
