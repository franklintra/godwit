import AppIntents

/// Control Center's button. It is in the app and in the widgets' extension, as
/// the system wants of a control that opens the app; it runs in the app.
struct NewMailIntent: AppIntent {
    static let title: LocalizedStringResource = "Nouveau message"
    static let description = IntentDescription("Ouvre un message vide dans Godwit.")
    static let supportedModes: IntentModes = .foreground(.immediate)

    /// What the app does with it.
    @MainActor static var open: (() -> Void)?

    @MainActor func perform() async throws -> some IntentResult {
        Self.open?()
        return .result()
    }
}
