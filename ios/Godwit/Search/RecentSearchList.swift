import GodwitKit
import SwiftUI

/// What the user searched for last, while the search field is empty.
struct RecentSearchList: View {
    @Binding var recents: RecentSearches
    let search: (RecentSearches.Item) -> Void

    var body: some View {
        List {
            Section {
                ForEach(recents.items) { item in
                    Button { search(item) } label: {
                        Label {
                            Text(verbatim: text(item)).foregroundStyle(Color.primary).lineLimit(2)
                        } icon: { Image(systemName: item.person == nil ? "magnifyingglass" : "person.crop.circle") }
                    }
                    .accessibilityHint("Relance cette recherche")
                    .rowFrame(isMail: false)
                    .swipeActions { Button("Effacer", systemImage: "trash", role: .destructive) { withAnimation { recents.remove(item) } } }
                }
            } header: {
                HStack {
                    Text("Recherches récentes")
                    Spacer()
                    Button("Effacer") { withAnimation { recents = RecentSearches() } }
                        .font(.subheadline).frame(minWidth: 44, minHeight: 44)
                        .accessibilityLabel("Effacer les recherches récentes")
                }
            }
        }
        .listStyle(.plain)
    }

    private func text(_ item: RecentSearches.Item) -> String {
        [item.person.map { "De : \($0.shown)" }, item.words.isEmpty ? nil : item.words].compactMap(\.self).joined(separator: " · ")
    }
}
