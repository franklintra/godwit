import Foundation
import GodwitKit

/// The engine's errors as the sheet says them.
enum ComposeError {
    static func text(_ error: any Error) -> String {
        guard let e = error as? EngineError else { return error.localizedDescription }
        for (code, text) in texts where e.is(code) { return text }
        switch e.code {
        case "send_blocked":
            struct Blocked: Decodable { var Plugin: String; var Message: String }
            return (try? e.detail.decode(Blocked.self)).map { "« \($0.Plugin) » refuse l'envoi : \($0.Message)" } ?? e.message
        case "simplelogin_error": return "SimpleLogin a répondu : \(e.message)"
        case "openpgp_failed", "openpgp_keys_missing": return pgp
        case "invalid_header": return "Un en-tête de ce brouillon n'est pas valide."
        default: return e.message.hasSuffix("not found") ? "Ce brouillon n'existe plus." : e.message
        }
    }

    private static let pgp = "Ce brouillon doit être signé ou chiffré avec OpenPGP, ce que l'iPhone ne sait pas faire. Envoyez-le depuis l'ordinateur."

    // A refusal's own code before the cause it wraps.
    private static let texts: [(String, String)] = [
        (ErrorCode.simpleloginRecipient, "SimpleLogin n'a pas pu préparer un destinataire : le message aurait montré votre vraie adresse. Vérifiez la connexion, puis réessayez."),
        (ErrorCode.maskRecipient, "Ajoutez d'abord un destinataire valide : l'adresse masquée dépend de lui."),
        (ErrorCode.simpleloginOff, "SimpleLogin n'est pas configuré. Activez-le dans les réglages."),
        (ErrorCode.simpleloginAuth, "SimpleLogin a refusé la clé d'API. Vérifiez-la dans les réglages."),
        (ErrorCode.simpleloginMailbox, "SimpleLogin ne connaît pas l'adresse de ce compte. Choisissez un autre compte."),
        (ErrorCode.simpleloginAliasNotFound, "Cette adresse masquée n'existe plus."),
        (ErrorCode.draftMasked, "Ce brouillon masque votre adresse : son expéditeur ne peut pas changer ici."),
        (ErrorCode.appleRelayAccount, "Le relais d'Apple n'accepte que l'adresse vers laquelle l'alias transfère. Envoyez depuis l'adresse de ce compte."),
        (ErrorCode.appleRelayRecipient, "Cette réponse passe par le relais d'Apple et ne peut aller qu'à ses adresses : les autres verraient votre vraie adresse."),
        (ErrorCode.appleRelayOpenpgp, "Une réponse par le relais d'Apple ne peut être ni signée ni chiffrée : la clé contient votre vraie adresse."),
        (ErrorCode.gpgNotFound, pgp), (ErrorCode.openpgpNoKey, pgp),
        (ErrorCode.draftElsewhere, "Un autre appareil envoie ce brouillon. Reprenez-le ici pour le modifier."),
        (ErrorCode.syncAccountUnreachable, "Le compte Godwit ne répond pas. Vérifiez la connexion et Tailscale, puis réessayez."),
        (ErrorCode.staleDraft, "Ce brouillon a été modifié ailleurs, ou il est déjà parti."),
        (ErrorCode.tooLarge, "Un message ne peut pas dépasser 25 Mo avec ses pièces jointes."),
        (ErrorCode.messageTooLarge, "Le texte de ce message est trop long."),
        (ErrorCode.receiveOnly, "Ce compte ne peut que recevoir."),
        (ErrorCode.localArchive, "Une archive locale ne peut pas envoyer de message."),
        (ErrorCode.identityNotFound, "Cette adresse n'appartient plus au compte."),
        (ErrorCode.accountNotFound, "Ce compte n'existe plus."),
        (ErrorCode.linkRef, "Un lien de ce brouillon renvoie à un message qui n'est plus là. Remplacez-le."),
        (ErrorCode.placeholder, "Ce brouillon contient un texte de remplacement entre accolades. Écrivez le vrai texte à sa place."),
        (ErrorCode.invalidState, "L'envoi a commencé et ne peut plus être annulé."),
        (ErrorCode.closed, "Godwit n'est pas encore prêt."),
        (ErrorCode.deadline, "Le serveur ne répond pas. Réessayez."),
    ]
}
