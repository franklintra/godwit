import AVFoundation
import SwiftUI
import VisionKit

/// The camera on a QR code, or a field for the link when there is no camera to use.
struct CodeScanner: View {
    let found: (SetupLink) -> Void

    private enum Camera { case asking, ready, refused, missing }
    @Environment(\.scenePhase) private var phase
    @State private var camera = Camera.asking
    @State private var wrongCode = false
    @State private var pastes = false

    var body: some View {
        ScrollView {
            VStack(spacing: 20) {
                viewfinder
                Text("Affichez le code dans Godwit sur l'autre appareil : Réglages › iPhone et iPad sur un Mac, Réglages › Configurer un autre appareil sur un iPhone ou un iPad.")
                    .multilineTextAlignment(.center).foregroundStyle(.secondary)
                if wrongCode {
                    Label("Ce code n'est pas un code de Godwit.", systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                }
                if pastes || camera == .refused || camera == .missing {
                    LinkField(found: take)
                } else {
                    Button("Coller un lien à la place") { pastes = true }.frame(minHeight: 44)
                }
            }
            .frame(maxWidth: 480).frame(maxWidth: .infinity).padding(24)
        }
        .scrollBounceBehavior(.basedOnSize)
        .navigationTitle("Scanner le code")
        .task { await askForCamera() }
        // Back from the system's settings, where the user may have allowed the camera.
        .onChange(of: phase) { _, now in if now == .active, camera == .refused { Task { await askForCamera() } } }
        .sensoryFeedback(.error, trigger: wrongCode) { _, now in now }
    }

    @ViewBuilder private var viewfinder: some View {
        switch camera {
        case .asking:
            RoundedRectangle(cornerRadius: 28).fill(.quaternary).aspectRatio(1, contentMode: .fit).frame(maxWidth: 360)
        case .ready:
            CameraView(read: take) { camera = .missing }
                .aspectRatio(1, contentMode: .fit).frame(maxWidth: 360).clipShape(.rect(cornerRadius: 28))
                .accessibilityLabel("Appareil photo, à diriger vers le code")
        case .refused:
            ContentUnavailableView {
                Label("L'appareil photo n'est pas autorisé", systemImage: "camera")
            } description: {
                Text("Autorisez-le dans les réglages, ou collez le lien ci-dessous.")
            } actions: {
                Button("Ouvrir les réglages") { PairingUI.openSystemSettings() }.buttonStyle(.bordered)
            }
        case .missing:
            ContentUnavailableView("Pas d'appareil photo disponible", systemImage: "camera", description: Text("Collez le lien affiché sous le code."))
        }
    }

    private func take(_ text: String) {
        if let link = SetupLink(text) { wrongCode = false; found(link) } else { wrongCode = true }
    }

    private func askForCamera() async {
        guard DataScannerViewController.isSupported else { camera = .missing; return }
        guard await AVCaptureDevice.requestAccess(for: .video) else { camera = .refused; return }
        // Off for another reason than the user's answer: Screen Time, for one.
        camera = DataScannerViewController.isAvailable ? .ready : .missing
    }
}

/// The link typed or pasted. It holds a key: hidden on screen, never learnt by
/// the keyboard, and cleared from the pasteboard once taken.
private struct LinkField: View {
    let found: (String) -> Void
    @State private var text = ""

    var body: some View {
        VStack(spacing: 12) {
            SecureField("Lien godwit://setup…", text: $text)
                .textContentType(nil).textInputAutocapitalization(.never).autocorrectionDisabled()
                .submitLabel(.go).onSubmit(use)
                .padding(.horizontal, 16).frame(minHeight: 48)
                .background(.quaternary, in: .rect(cornerRadius: 14))
            HStack {
                PasteButton(payloadType: String.self) { texts in
                    guard let first = texts.first else { return }
                    Task { @MainActor in text = first; use() }
                }
                .buttonBorderShape(.capsule)
                Spacer()
                Button("Continuer", action: use).buttonStyle(.borderedProminent).buttonBorderShape(.capsule).disabled(text.isEmpty)
            }
        }
    }

    private func use() {
        let link = text
        text = ""
        if SetupLink(link) != nil { UIPasteboard.general.items = [] }
        found(link)
    }
}

private struct CameraView: UIViewControllerRepresentable {
    let read: (String) -> Void
    let failed: () -> Void

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    func makeUIViewController(context: Context) -> DataScannerViewController {
        let scanner = DataScannerViewController(recognizedDataTypes: [.barcode(symbologies: [.qr])], isHighlightingEnabled: true)
        scanner.delegate = context.coordinator
        return scanner
    }

    func updateUIViewController(_ scanner: DataScannerViewController, context: Context) {
        context.coordinator.parent = self
        guard !scanner.isScanning else { return }
        do { try scanner.startScanning() } catch { Task { failed() } }
    }

    static func dismantleUIViewController(_ scanner: DataScannerViewController, coordinator: Coordinator) { scanner.stopScanning() }

    @MainActor final class Coordinator: DataScannerViewControllerDelegate {
        var parent: CameraView
        init(_ parent: CameraView) { self.parent = parent }

        func dataScanner(_ scanner: DataScannerViewController, didAdd added: [RecognizedItem], allItems: [RecognizedItem]) {
            for case .barcode(let code) in added { if let text = code.payloadStringValue { parent.read(text); return } }
        }

        func dataScanner(_ scanner: DataScannerViewController, becameUnavailableWithError error: DataScannerViewController.ScanningUnavailable) { parent.failed() }
    }
}
