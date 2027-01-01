import Foundation

/// A folder of the user's, with the folders under it. `folder` is nil for a
/// parent that is only named in its children's paths.
public struct FolderNode: Identifiable, Hashable, Sendable {
    /// Its account and path: the same from one launch to the next.
    public var id: String
    public var name: String
    public var folder: Core.Folder?
    public var children: [FolderNode] = []
    /// Unread mail in it and under it.
    public var unread = 0
}

/// An account's folders as the sidebar shows them, by the desktop's rules
/// (app/mail_sidebar.go, sidebarFolders).
public struct FolderTree: Hashable, Sendable {
    /// The folders with a role, in the order Mail lists them.
    public var roles: [Core.Folder] = []
    public var own: [FolderNode] = []

    /// core's roles that get a row; Gmail's Starred has the role "flagged".
    public static let roleOrder = ["inbox", "flagged", "drafts", "sent", "archive", "junk", "trash"]

    public init(_ folders: [Core.Folder]) {
        roles = Self.roleOrder.compactMap { role in folders.first { $0.role == role } }
        let root = Branch()
        for f in folders where f.role.isEmpty {
            var path = f.delim.isEmpty ? [f.name] : f.name.components(separatedBy: f.delim).filter { !$0.isEmpty }
            if path.isEmpty { path = [f.name] }
            // Folders under one with a role (Courier's INBOX.Projets) show at the top.
            var top = 0
            for r in folders where !r.role.isEmpty && !f.delim.isEmpty && f.name.hasPrefix(r.name + f.delim) {
                top = max(top, min(r.name.components(separatedBy: f.delim).count, path.count - 1))
            }
            var at = root
            for (i, name) in path.enumerated() where i >= top {
                let key = path[...i].joined(separator: "\u{0}")
                let next = at.children[key] ?? Branch(name: name)
                at.children[key] = next
                next.unread += f.unread
                at = next
            }
            at.folder = f
        }
        own = root.nodes(account: folders.first?.accountID ?? 0)
    }

    /// The unread mail of the rows that show a count: what a closed account says.
    /// What the user sent, wrote or threw away counts for nothing, and Gmail's
    /// Starred holds mail that the other rows count already.
    public var unread: Int {
        roles.filter { $0.role == "inbox" || $0.role == "archive" }.reduce(0) { $0 + $1.unread } + own.reduce(0) { $0 + $1.unread }
    }

    /// Every folder with its depth, parents first: for a flat list.
    public var flat: [(node: FolderNode, depth: Int)] {
        func walk(_ nodes: [FolderNode], _ depth: Int) -> [(node: FolderNode, depth: Int)] {
            nodes.flatMap { [(node: $0, depth: depth)] + walk($0.children, depth + 1) }
        }
        return walk(own, 0)
    }

    private final class Branch {
        let name: String
        var folder: Core.Folder?
        var unread = 0
        var children: [String: Branch] = [:]
        init(name: String = "") { self.name = name }

        func nodes(account: Int) -> [FolderNode] {
            children.sorted { a, b in
                let order = a.value.name.compare(b.value.name, options: [.caseInsensitive, .diacriticInsensitive, .numeric])
                return order == .orderedSame ? a.key < b.key : order == .orderedAscending
            }.map { key, b in
                FolderNode(id: "\(account)\u{0}\(key)", name: b.name, folder: b.folder, children: b.nodes(account: account), unread: b.unread)
            }
        }
    }
}

extension Array where Element == Core.Account {
    /// The accounts attached to none, or to one no longer there.
    public var topLevel: [Core.Account] {
        filter { a in a.parentID == 0 || !contains { $0.id == a.parentID && $0.parentID == 0 } }
    }

    /// The accounts shown under account id; a deeper chain nests nothing, so
    /// that topLevel and children show each account once.
    public func children(of id: Int) -> [Core.Account] {
        contains { $0.id == id && $0.parentID == 0 } ? filter { $0.parentID == id && $0.id != id } : []
    }
}
