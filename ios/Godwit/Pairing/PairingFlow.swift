import GodwitKit
import SwiftUI

/// The set-up from another device: a code, what it brings, the user's choice, the result.
@MainActor @Observable
final class PairingFlow {
    enum Step {
        case scan, receiving
        case preview(Core.DeviceTransferPreview)
        case applying(Core.DeviceTransferPreview)
        case done(Core.DeviceTransferResult)
        case failed(TransferFailure)
    }

    private(set) var step = Step.scan
    /// The number that the other device shows too while it waits for its user, "" before and after.
    private(set) var check = ""
    /// The addresses to add.
    var chosen: Set<String> = []
    var canRetry: Bool { link != nil }
    var isReceiving: Bool { if case .receiving = step { true } else { false } }
    var isApplying: Bool { if case .applying = step { true } else { false } }

    /// Kept until the transfer came through, then forgotten: it holds the key.
    @ObservationIgnored private var link: SetupLink?
    @ObservationIgnored private var work: Task<Void, Never>?

    /// A code that the user scanned or pasted here.
    func open(_ link: SetupLink, model: AppModel) {
        guard !isApplying else { return }
        self.link = link
        guard link.isSupported else { fail(.version); return }
        receive(model)
    }

    /// A link from another app or a web page, which can name a stranger's
    /// device: it is never followed, and does not disturb a set-up under way.
    func refuse() {
        switch step {
        case .scan, .failed: stop(); fail(.fromOutside)
        default: break
        }
    }

    /// Fetches what the other device offers. Nothing is saved before `apply`.
    func receive(_ model: AppModel) {
        guard let link else { step = .scan; return }
        work?.cancel()
        (step, check) = (.receiving, "")
        work = Task {
            do {
                // The engine may still be starting.
                while model.state == .starting { try await Task.sleep(for: .milliseconds(100)) }
                let preview = try await model.engine.receiveDeviceTransfer(url: link.text, deviceName: UIDevice.current.name)
                try Task.checkCancellation()
                self.link = nil
                chosen = Set(preview.accounts.filter(\.canBeAdded).map(\.email))
                step = .preview(preview)
            } catch {
                if !Task.isCancelled { fail(TransferFailure(error)) }
            }
        }
    }

    func apply(_ model: AppModel) {
        guard case .preview(let preview) = step else { return }
        step = .applying(preview)
        let emails = preview.accounts.map(\.email).filter(chosen.contains)
        // Not `work`: once started, it ends whatever happens to the sheet.
        Task {
            // A code can give a device in use other servers and another Godwit account: an unlocked phone in other
            // hands is not enough for that. A new one has nothing to lose yet.
            if !model.accounts.isEmpty, await !SharingFlow.isOwner("Changer les comptes et les serveurs de cet appareil") {
                step = .preview(preview)
                return
            }
            do {
                step = .done(try await model.engine.applyDeviceTransfer(id: preview.id, emails: emails))
                // Another server took the place of the one that knows this device.
                if !preview.pushHost.isEmpty { await PushRegistration.shared.refresh(model: model) }
            } catch { fail(TransferFailure(error)) }
        }
    }

    /// Reads the number to show, at each move of a transfer.
    func follow(_ model: AppModel) async {
        guard case .receiving = step, let status = try? await model.engine.deviceTransferStatus(), case .receiving = step else { return }
        check = status.receivingCheck
    }

    func scanAgain() { stop(); step = .scan }

    /// Drops the key and any transfer on its way.
    func stop() { work?.cancel(); work = nil; link = nil }

    private func fail(_ why: TransferFailure) {
        if !why.canRetry { link = nil }
        step = .failed(why)
    }
}

extension Core.DeviceTransferAccount {
    /// This device can use it, and does not have it yet.
    var canBeAdded: Bool { problem.isEmpty && !exists }
}

/// Small pieces the set-up screens share.
enum PairingUI {
    @MainActor static var device: String { UIDevice.current.userInterfaceIdiom == .pad ? "iPad" : "iPhone" }

    static func count(_ n: Int, _ noun: String) -> String { "\(n) \(noun)\(n > 1 ? "s" : "")" }

    @MainActor static func openSystemSettings() {
        if let url = URL(string: UIApplication.openSettingsURLString) { UIApplication.shared.open(url) }
    }
}

/// A page's one main action, as wide as the text above it.
struct PairingButton: View {
    let title: String
    var busy = false
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            ZStack {
                Text(title).opacity(busy ? 0 : 1)
                if busy { ProgressView() }
            }
            .fontWeight(.semibold).frame(maxWidth: .infinity)
        }
        .buttonStyle(.glassProminent).controlSize(.extraLarge)
        .disabled(busy)
        .accessibilityLabel(title)
    }
}

/// The six digits that both devices show, read in two halves.
struct CheckNumber: View {
    let digits: String

    var body: some View {
        Text(verbatim: digits.count == 6 ? "\(digits.prefix(3)) \(digits.suffix(3))" : digits)
            .font(.system(size: 52, weight: .semibold, design: .rounded)).monospacedDigit()
            .lineLimit(1).minimumScaleFactor(0.5)
            .padding(.horizontal, 28).padding(.vertical, 14).background(.quaternary, in: .rect(cornerRadius: 22))
            .accessibilityLabel(Text(verbatim: digits.map(String.init).joined(separator: " ")))
    }
}

/// A calm page: an icon, a sentence, and its actions at the bottom.
struct PairingPage<Actions: View>: View {
    let icon: String
    let title: String
    var text = ""
    @ViewBuilder var actions: Actions

    var body: some View {
        ScrollView {
            VStack(spacing: 16) {
                Image(systemName: icon).font(.system(size: 56)).foregroundStyle(.tint).symbolRenderingMode(.hierarchical)
                    .accessibilityHidden(true)
                Text(title).font(.title2.bold())
                if !text.isEmpty { Text(verbatim: text).foregroundStyle(.secondary) }
            }
            .multilineTextAlignment(.center)
            .frame(maxWidth: 440).frame(maxWidth: .infinity)
            .padding(.horizontal, 32).padding(.vertical, 24)
        }
        .defaultScrollAnchor(.center, for: .alignment)
        .scrollBounceBehavior(.basedOnSize)
        .safeAreaInset(edge: .bottom) {
            VStack(spacing: 12) { actions }.frame(maxWidth: 440).padding(.horizontal, 24).padding(.bottom, 16)
        }
    }
}
