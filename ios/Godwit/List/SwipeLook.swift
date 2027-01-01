import GodwitKit
import SwiftUI

extension SwipeButton {
    /// Its name on the button of a row.
    func title(isUnread: Bool = true, isStarred: Bool = false) -> String {
        switch self {
        case .read: isUnread ? "Lu" : "Non lu"
        case .archive: "Archiver"
        case .inbox: "Boîte de réception"
        case .trash, .purge: "Supprimer"
        case .snooze: "En attente"
        case .star: isStarred ? "Retirer le suivi" : "Suivre"
        case .move: "Déplacer"
        case .junk: "Indésirable"
        }
    }

    func symbol(isUnread: Bool = true, isStarred: Bool = false) -> String {
        switch self {
        case .read: isUnread ? "envelope.open" : "envelope.badge"
        case .archive: "archivebox"
        case .inbox: "tray"
        case .trash, .purge: "trash"
        case .snooze: "clock"
        case .star: isStarred ? "star.slash" : "star"
        case .move: "folder"
        case .junk: "xmark.bin"
        }
    }

    var colour: Color {
        switch self {
        case .read: .blue
        case .archive: .purple
        case .inbox: .indigo
        case .trash, .purge: .red
        case .snooze: .teal
        case .star: .orange
        case .move: .cyan
        case .junk: .brown
        }
    }
}

extension SwipeAction {
    /// Its name in the settings.
    var title: String {
        switch self {
        case .none: "Aucun"
        case .read: "Lu/Non lu"
        case .archive: "Archiver"
        case .trash: "Corbeille"
        case .snooze: "Mettre en attente"
        case .star: "Suivre"
        case .move: "Déplacer"
        case .junk: "Indésirable"
        }
    }
}

extension SwipeChoices {
    /// Where the device keeps them.
    static let key = "swipes"
}
