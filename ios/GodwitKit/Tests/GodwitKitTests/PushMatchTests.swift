import Foundation
import Testing
@testable import GodwitKit

private func ref(_ id: Int, _ from: String, _ subject: String = "Dîner", at seconds: Double = 100, folder: Int = 1) -> Core.MessageRef {
    var m = Core.MessageRef()
    (m.id, m.from, m.subject, m.folderID) = (id, from, subject, folder)
    (m.date, m.sentAt) = (GoTime(Date(timeIntervalSince1970: seconds)), GoTime(Date(timeIntervalSince1970: seconds)))
    return m
}

private func reply(_ to: String...) -> Core.Draft {
    var d = Core.Draft()
    d.to = to
    return d
}

@Test func aBorrowedMessageIDIsNotTheMail() {
    let found = [ref(2, "Mallory <m@evil.example>", at: 200), ref(1, "Alice <Alice@x.fr>")]
    #expect(PushMatch.copies(found, from: "alice@x.fr").map(\.id) == [1])
    #expect(PushMatch.copies(found, from: "bob@x.fr").isEmpty)
    #expect(PushMatch.copies(found, from: "").map(\.id) == [2, 1])
}

@Test func onlyAReplyToTheSenderShownGoesUnseen() {
    let alice = ref(1, "Alice <alice@x.fr>")
    #expect(PushMatch.maySend(reply("Alice <Alice@x.fr>"), answering: [alice], to: "alice@x.fr"))
    #expect(PushMatch.maySend(reply("alice@x.fr"), answering: [alice, ref(3, "alice@x.fr", folder: 2)], to: "alice@x.fr"))
    #expect(!PushMatch.maySend(reply("m@evil.example"), answering: [alice], to: "alice@x.fr"))
    #expect(!PushMatch.maySend(reply("alice@x.fr", "list@x.fr"), answering: [alice], to: "alice@x.fr"))
    #expect(!PushMatch.maySend(reply("alice@x.fr"), answering: [alice, ref(2, "alice@x.fr", "Autre")], to: "alice@x.fr"))
    #expect(!PushMatch.maySend(reply("alice@x.fr"), answering: [alice, ref(2, "alice@x.fr", at: 200)], to: "alice@x.fr"))
    #expect(!PushMatch.maySend(reply("alice@x.fr"), answering: [], to: "alice@x.fr"))
    #expect(!PushMatch.maySend(reply("alice@x.fr"), answering: [alice], to: ""))
    #expect(!PushMatch.maySend(reply(), answering: [alice], to: "alice@x.fr"))
}

@Test func archivingLeavesWhatCameSince() {
    func mail(_ id: Int, at seconds: Double, folder: Int = 1) -> Core.MessageSummary {
        var m = Core.MessageSummary()
        (m.id, m.folderID, m.date) = (id, folder, GoTime(Date(timeIntervalSince1970: seconds)))
        return m
    }
    let talk = [mail(1, at: 50), mail(2, at: 60, folder: 9), mail(3, at: 100), mail(4, at: 100), mail(5, at: 150)]
    #expect(PushMatch.toArchive([ref(3, "a@x.fr")], in: talk, inboxes: [1]) == [3, 1])
    #expect(PushMatch.toArchive([ref(3, "a@x.fr", folder: 9)], in: talk, inboxes: [1]) == [1])
    #expect(PushMatch.toArchive([], in: talk, inboxes: [1]).isEmpty)
}
