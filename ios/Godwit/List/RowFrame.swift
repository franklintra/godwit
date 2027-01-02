import SwiftUI
import UIKit

/// The margins of a row in the iPad's middle column. The column's title and its
/// search field keep the system's margin, and the shape of the row chosen starts
/// there too, as in the sidebar. What the row says is inside that shape: so the
/// dot of an unread mail is clear of the column's edge and of the sidebar, and
/// every list has the same line for its text. A narrow window is an iPhone's, and keeps its rows.
private struct RowFrame: ViewModifier {
    let isSelected: Bool
    /// The row has no dot, and its text starts where that of the others does.
    let leavesDot: Bool
    /// Its text starts after the dot's place; else it has an icon, and the list finds the line by itself.
    let isMail: Bool
    @Environment(\.windowWidth) private var width
    @ScaledMetric(relativeTo: .headline) private var dot = MailRowView.dot
    @State private var isHovered = false

    /// The system's own margin in a column, and the air inside the shape.
    private static let edge: CGFloat = 16, air: CGFloat = 12

    func body(content: Content) -> some View {
        let text = dot + MailRowView.gap
        if width == .regular {
            content
                // A list with the keyboard's focus writes its chosen row in white, for a strong colour behind it: this shape is pale.
                // Color.primary is the label's colour itself; the styles .primary and .secondary follow what the list set.
                .environment(\.backgroundProminence, .standard).foregroundStyle(Color.primary)
                .background { NoFocusRing() }
                .padding(.leading, leavesDot ? text : 0)
                .frame(maxWidth: .infinity, alignment: .leading)
                .alignmentGuide(.listRowSeparatorLeading) { isMail ? $0[.leading] + text : $0[.listRowSeparatorLeading] }
                .alignmentGuide(.listRowSeparatorTrailing) { $0[.trailing] }
                .listRowInsets(EdgeInsets(top: 10, leading: Self.edge + Self.air, bottom: 10, trailing: Self.edge + Self.air))
                .listRowSeparator(isSelected ? .hidden : .automatic, edges: .bottom)
                .listRowBackground(
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .fill(isSelected ? Color(.secondarySystemFill) : isHovered ? Color(.quaternarySystemFill) : .clear)
                        .padding(.horizontal, Self.edge).padding(.vertical, 1))
                .onHover { isHovered = $0 }
        } else { content }
    }
}

/// Takes the blue frame of the keyboard's focus off the cell that this is in: the
/// chosen row has its shape already, and the frame is as wide as the column. SwiftUI's focusEffectDisabled does not reach a list's cells.
private struct NoFocusRing: UIViewRepresentable {
    final class Probe: UIView {
        override func didMoveToWindow() {
            super.didMoveToWindow()
            var view: UIView? = self
            while let now = view, !(now is UICollectionViewCell) { view = now.superview }
            view?.focusEffect = nil
        }
        override func layoutSubviews() { super.layoutSubviews(); didMoveToWindow() }
    }
    func makeUIView(context: Context) -> Probe {
        let probe = Probe()
        probe.isUserInteractionEnabled = false
        return probe
    }
    func updateUIView(_ probe: Probe, context: Context) { probe.setNeedsLayout() }
}

extension View {
    /// The margins and the background of a row of the middle column.
    func rowFrame(isSelected: Bool = false, leavesDot: Bool = false, isMail: Bool = true) -> some View {
        modifier(RowFrame(isSelected: isSelected, leavesDot: leavesDot, isMail: isMail))
    }
}

/// A short choice or a few lines about some mail: half a sheet on the iPhone; on
/// the iPad, a popover by what it is about or a card, where half a sheet would
/// hang at the bottom, mostly empty.
private struct ChoiceFrame: ViewModifier {
    @Environment(\.windowWidth) private var width

    func body(content: Content) -> some View {
        if width == .regular {
            content.frame(minWidth: 340, idealWidth: 380, minHeight: 320, idealHeight: 480).presentationSizing(.form)
        } else { content.presentationDetents([.medium, .large]) }
    }
}

extension View { func choiceFrame() -> some View { modifier(ChoiceFrame()) } }
