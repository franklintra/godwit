import Foundation

/// What Wit does, in the user's words.
public enum WitWords {
    /// The tools that sort mail.
    public static let batches = ["move_to_trash", "archive_mail", "mark_as_spam", "mark_as_read", "mark_as_unread", "star_mail", "unstar_mail"]

    /// What a call does or did, as one line: "Recherche « facture »", "3 messages lus".
    public static func line(_ calls: [WitCall], isLive: Bool) -> String {
        guard let first = calls.first else { return "" }
        let n = calls.count, tool = base(first.name)
        switch tool {
        case "search_mail", "search_messages", "search", "search_message_bodies", "semantic_search_messages":
            let place = first.name.hasPrefix("mcp_") ? "l'archive" : "les e-mails"
            if n > 1 { return "\(n) recherches dans \(place)" }
            return first.query.isEmpty ? "Recherche dans \(place)" : "Recherche dans \(place) : « \(clip(first.query, 60)) »"
        case "get_message": return n > 1 ? "\(n) messages lus" : isLive ? "Lecture d'un message" : "1 message lu"
        case "get_thread", "list_thread": return n > 1 ? "\(n) conversations lues" : isLive ? "Lecture d'une conversation" : "1 conversation lue"
        case "read_attachment": return n > 1 ? "\(n) pièces jointes lues" : isLive ? "Lecture d'une pièce jointe" : "1 pièce jointe lue"
        default:
            let what = name(first.name)
            if n > 1 { return "\(what) (\(n) fois)" }
            return first.query.isEmpty || tool == "create_draft" ? what : "\(what) : « \(clip(first.query, 60)) »"
        }
    }

    public static func symbol(_ tool: String) -> String {
        let tool = base(tool)
        if tool.hasPrefix("search") || tool.hasPrefix("find") || tool == "semantic_search_messages" { return "magnifyingglass" }
        if tool.contains("hermes") { return "bubble.left.and.text.bubble.right" }
        if tool.contains("person") || tool.contains("contact") || tool.contains("people") || tool.contains("profile") { return "person.crop.circle" }
        if tool.contains("attachment") { return "paperclip" }
        if tool.contains("draft") || tool.contains("reply") || tool.contains("forward") { return "square.and.pencil" }
        if tool.contains("message") || tool.contains("thread") || tool.contains("mail") { return "envelope" }
        return "wrench.and.screwdriver"
    }

    /// A tool's name: what it does, or its own in plain letters.
    public static func name(_ tool: String) -> String {
        let plain = base(tool)
        if let known = names[plain] { return known }
        let words = plain.split(separator: "_").joined(separator: " ")
        return words.prefix(1).uppercased() + words.dropFirst()
    }

    /// What an approval is asked for.
    public static func wish(_ tool: String, count: Int = 1) -> String {
        let mails = count == 1 ? "1 e-mail" : "\(count) e-mails"
        switch base(tool) {
        case "create_draft": return "Créer un brouillon"
        case "reply_to_mail": return "Préparer une réponse"
        case "forward_mail": return "Préparer un transfert"
        case "edit_draft": return "Modifier un brouillon"
        case "delete_draft": return "Supprimer un brouillon"
        case "move_to_trash": return "Mettre \(mails) à la corbeille"
        case "archive_mail": return "Archiver \(mails)"
        case "mark_as_spam": return "Déplacer \(mails) dans les indésirables"
        case "mark_as_read": return "Marquer \(mails) comme lu\(count == 1 ? "" : "s")"
        case "mark_as_unread": return "Marquer \(mails) comme non lu\(count == 1 ? "" : "s")"
        case "star_mail": return "Suivre \(mails)"
        case "unstar_mail": return "Retirer le suivi de \(mails)"
        case "unsubscribe": return "Se désabonner"
        case "open_link_in_browser": return "Ouvrir un lien"
        case "set_reply_deadline": return "Fixer une date de réponse"
        case "create_skill": return "Créer une compétence"
        case "propose_rule": return "Créer une règle"
        default: return name(tool)
        }
    }

    /// What sorting did at once.
    public static func sorted(_ tool: String, _ count: Int) -> String {
        let mails = count == 1 ? "1 e-mail" : "\(count) e-mails", s = count == 1 ? "" : "s"
        return switch tool {
        case "move_to_trash": "\(mails) à la corbeille"
        case "archive_mail": "\(mails) archivé\(s)"
        case "mark_as_spam": "\(mails) dans les indésirables"
        case "mark_as_read": "\(mails) marqué\(s) comme lu\(s)"
        case "mark_as_unread": "\(mails) marqué\(s) comme non lu\(s)"
        case "star_mail": "\(mails) suivi\(s)"
        case "delete_mail": "\(mails) supprimé\(s)"
        default: "Suivi retiré de \(mails)"
        }
    }

    /// A tool's name without its server's: mcp_<server>_<tool>_<six hex digits>.
    static func base(_ tool: String) -> String {
        guard let m = tool.wholeMatch(of: #/mcp_\d+_(.+)_[0-9a-f]{6}/#) else { return tool }
        return String(m.1)
    }

    private static let names = [
        "search_contacts": "Recherche dans les contacts", "search_people": "Recherche d'une personne", "find_contact_candidates": "Recherche d'une personne",
        "classify_mail": "Tri des e-mails", "list_skills": "Lecture des compétences", "use_skill": "Compétence", "read_skill_file": "Lecture d'une compétence",
        "get_account_profile": "Lecture de votre profil", "storage_usage": "Lecture de l'espace occupé", "get_all_links": "Lecture des liens",
        "list_drafts": "Lecture des brouillons", "get_draft": "Lecture d'un brouillon", "list_rules": "Lecture des règles", "delete_mail": "Suppression d'e-mails",
        "propose_cleanup": "Liste de nettoyage", "undo_cleanup": "Nettoyage annulé", "cleanup_record": "Lecture de l'historique de nettoyage",
        "create_draft": "Brouillon", "reply_to_mail": "Réponse", "forward_mail": "Transfert", "edit_draft": "Brouillon modifié", "delete_draft": "Brouillon supprimé",
        "move_to_trash": "Mise à la corbeille", "archive_mail": "Archivage", "mark_as_spam": "Indésirables", "mark_as_read": "Marqués comme lus",
        "mark_as_unread": "Marqués comme non lus", "star_mail": "Suivi", "unstar_mail": "Suivi retiré", "unsubscribe": "Désabonnement",
        "open_link_in_browser": "Ouverture d'un lien", "set_reply_deadline": "Date de réponse", "propose_rule": "Règle", "create_skill": "Compétence",
        "ask_user_question": "Question", "update_draft": "Texte du message", "update_selection": "Texte sélectionné",
        "ask_hermes": "Question à Hermes", "get_person_profile": "Lecture d'une fiche", "get_person_card": "Lecture d'une fiche",
        "find_chat": "Recherche d'une discussion", "timeline": "Lecture des échanges", "list_messages": "Lecture des messages", "list_calendar_events": "Lecture de l'agenda",
        "search_person_files": "Recherche de fichiers", "search_media": "Recherche de fichiers", "get_meeting_context": "Lecture d'une réunion",
    ]

    public static func clip(_ s: String, _ n: Int) -> String { s.count > n ? s.prefix(n).trimmingWhitespace + "…" : s }

    /// What a thought is about: its last title while it goes on, then its first,
    /// else its first sentence (the desktop's thoughtTitle).
    public static func title(ofThought text: String, isLive: Bool) -> String {
        func plain(_ s: some StringProtocol) -> String { WitInline.runs(String(s), isOpen: false).map(\.text).joined().trimmingWhitespace }
        let lines = text.split(whereSeparator: \.isNewline)
        let titles = lines.compactMap { line -> String? in
            if let m = line.wholeMatch(of: #/\s*#{1,6}\s+(.+?)[\s#]*/#) { return plain(m.1) }
            if let m = line.wholeMatch(of: #/\s*\*\*([^*]+)\*\*\s*/#) { return plain(m.1) }
            return nil
        }
        if isLive || !titles.isEmpty { return clip((isLive ? titles.last : titles.first) ?? "", 80) }
        let first = lines.lazy.map { plain($0) }.first { !$0.isEmpty } ?? ""
        let end = first.firstIndex { ".!?".contains($0) }.map { first.index(after: $0) } ?? first.endIndex
        return clip(String(first[..<end]), 80)
    }

    public static func duration(_ d: Duration) -> String {
        let s = max(1, Int((Double(d.components.seconds) + Double(d.components.attoseconds) / 1e18).rounded()))
        return s < 60 ? "\(s) s" : "\(s / 60) min \(s % 60) s"
    }

    // MARK: Failures

    /// Why there is no answer (WitTurn.failed): the server's own reason says more than the run's.
    public static func failure(_ reason: String) -> String {
        let parts = reason.split(separator: ":"), isRun = parts.first == "ai"
        if parts.count > 2, let text = sentence(String(parts[2])) { return text }
        if isRun, parts.count > 1 {
            switch parts[1] {
            case "unauthorized": return sentence("wit_key")!
            case "rate_limited": return sentence("wit_busy")!
            case "unavailable": return sentence("wit_unreachable")!
            case "bad_response": return "La réponse du modèle est incompréhensible. Réessayez, ou choisissez un autre modèle."
            case "incomplete", "cut": return "La réponse s'est arrêtée avant la fin. Réessayez."
            case "stale": return "Le contenu a changé entre-temps. Recommencez."
            case "blocked": return "Le masquage a bloqué cette demande : elle contient une donnée à protéger."
            default: break
            }
        }
        return sentence(reason) ?? "Wit n'a pas pu répondre. Réessayez."
    }

    /// The engine's codes that concern Wit; nil for another.
    public static func sentence(_ code: String) -> String? {
        switch code {
        case "wit_key", ErrorCode.modelAuth, ErrorCode.modelForbidden: "Le serveur de Wit a refusé la clé. Scannez à nouveau le code du Mac."
        case "wit_model", ErrorCode.modelNotFound: "Le serveur de Wit ne propose plus ce modèle. Choisissez-en un autre."
        case "wit_busy": "Trop de demandes en ce moment. Réessayez dans un instant."
        case "wit_unavailable", ErrorCode.modelUnavailable: "Le serveur de Wit répond, mais pas ses modèles. Réessayez plus tard."
        case "wit_unreachable": "Le serveur de Wit est injoignable. Vérifiez la connexion et Tailscale, puis réessayez."
        case "wit_timeout": "Le serveur de Wit met trop de temps à répondre. Réessayez."
        case "wit_answer", "wit_server": "L'adresse enregistrée n'est pas celle d'un serveur Wit. Scannez à nouveau le code du Mac."
        case "wit_off", ErrorCode.aiNotConfigured, ErrorCode.modelServiceNotFound: "Wit n'est pas réglé sur cet appareil. Scannez à nouveau le code du Mac."
        case ErrorCode.runActive: "Wit répond encore. Attendez la fin, ou arrêtez-le."
        case ErrorCode.skillDisabled, ErrorCode.skillNotFound: "Cette compétence est désactivée. Vous la trouvez dans Réglages › Wit."
        case ErrorCode.staleDraft: "Ce brouillon a changé entre-temps. Recommencez."
        case ErrorCode.staleApproval: "Le contenu a changé entre-temps. Recommencez."
        case ErrorCode.draftGone: "Ce brouillon n'est plus là. Il a peut-être été envoyé ou supprimé."
        case ErrorCode.cleanupExpired: "Cette liste a plus de 24 heures. Demandez-en une nouvelle à Wit."
        case ErrorCode.cleanupNotFound: "Cette liste n'existe plus."
        case ErrorCode.aiDeleteOff: "La suppression par Wit est désactivée."
        case ErrorCode.invalidState: "Trop tard : cela a changé entre-temps."
        case ErrorCode.closed: "Le moteur de Godwit s'est arrêté. Fermez l'app, puis rouvrez-la."
        default: nil
        }
    }

    /// What went wrong with a call; "" for a cancellation.
    public static func sentence(_ error: any Error) -> String {
        if error is CancellationError { return "" }
        guard let e = error as? EngineError else { return "Wit n'a pas pu répondre. Réessayez." }
        if e.is(ErrorCode.canceled) { return "" }
        return sentence(e.code) ?? sentence(e.cause) ?? "Wit n'a pas pu le faire. Réessayez."
    }

    /// What FailQuestion keeps of a refusal, for `failure` to read.
    public static func reason(_ error: any Error) -> String {
        guard let e = error as? EngineError else { return "error" }
        return e.code.isEmpty ? e.cause.isEmpty ? "error" : e.cause : e.code
    }

    /// Why a tool did not do its work: the engine's words are English, and for the model.
    public static func toolFailure(_ error: String) -> String {
        let low = error.lowercased()
        func says(_ words: String...) -> Bool { words.contains(where: low.contains) }
        if says("not found", "no such", "gone") { return "Introuvable." }
        if says("timeout", "timed out", "deadline exceeded", "too long") { return "Trop long : abandonné." }
        if says("unreachable", "no such host", "connection refused", "network", "could not connect") { return "Serveur injoignable." }
        if says("unauthorized", "forbidden", "401", "403", "not allowed", "denied") { return "Accès refusé." }
        if says("busy", "429", "rate") { return "Serveur occupé." }
        if says("does not provide an unsubscribe") { return "Cet e-mail ne propose pas de désabonnement." }
        if says("cancel") { return "Arrêté." }
        return "Cela n'a pas marché."
    }

    // MARK: Rules

    static func trigger(_ kind: String, _ value: String) -> String {
        switch kind {
        case "label": "Quand l'étiquette « \(value) » est posée"
        case "security": value == "dangerous" ? "Quand un e-mail est jugé dangereux" : "Quand un e-mail est jugé suspect"
        case "daily": "Une fois par jour"
        default: "Quand un e-mail arrive"
        }
    }

    private static let places = ["inbox": "Boîte de réception", "archive": "Archives", "junk": "Indésirables", "trash": "Corbeille"]

    static func condition(_ field: String, _ op: String, _ value: String, _ label: (String) -> String) -> String {
        if field == "attachments" { return value == "no" ? "sans pièce jointe" : "avec une pièce jointe" }
        if field == "age" { return "plus de \(value) jour\(value == "1" ? "" : "s")" }
        let name = ["from": "l'expéditeur", "to": "le destinataire", "subject": "l'objet", "body": "le texte", "label": "l'étiquette", "folder": "le dossier"][field] ?? field
        let verb = ["contains": "contient", "not_contains": "ne contient pas", "is": "est"][op] ?? op
        return "\(name) \(field == "label" || field == "folder" ? op == "not_contains" ? "n'est pas" : "est" : verb) « \(field == "label" ? label(value) : field == "folder" ? places[value] ?? value : value) »"
    }

    static func action(_ kind: String, _ label: String, _ to: String, _ dir: String) -> String {
        switch kind {
        case "label": "poser l'étiquette « \(label) »"
        case "unlabel": "retirer l'étiquette « \(label) »"
        case "read": "marquer comme lu"
        case "star": "suivre"
        case "archive": "archiver"
        case "junk": "déplacer dans les indésirables"
        case "trash": "mettre à la corbeille"
        case "block": "bloquer l'expéditeur"
        case "stop": "ignorer les règles suivantes"
        case "forward": "transférer à \(to)"
        case "pdf": "enregistrer en PDF dans \(dir)"
        case "eml": "enregistrer l'original dans \(dir)"
        case "attachments": "enregistrer les pièces jointes dans \(dir)"
        case "draft_reply": "préparer une réponse"
        case "key_points": "noter les points clés dans \(dir)"
        default: kind
        }
    }

    /// Why mail is on a cleanup list apart.
    public static func protection(_ kind: String) -> String {
        switch kind {
        case "starred": "Suivis"
        case "answered": "Vous y avez répondu"
        case "replied": "Conversations où vous avez écrit"
        case "deadline": "Avec une date de réponse"
        case "draft": "Brouillons"
        case "contact": "De personnes à qui vous avez écrit"
        case "recent": "Reçus ces 30 derniers jours"
        default: "Protégés"
        }
    }
}
