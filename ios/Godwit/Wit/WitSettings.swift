import GodwitKit
import SwiftUI

/// « Wit »: where it answers, with what, and what it may do by itself.
struct WitSettings: View {
    @Environment(AppModel.self) private var model
    @Environment(SettingsDraft.self) private var draft
    @State private var server: WitServer?
    @State private var tools: [Core.MCPServer] = []
    @State private var state = Check.none
    @State private var asksForget = false
    @State private var failure = ""

    private enum Check: Equatable { case none, running, works, fails(String) }

    var body: some View {
        let wit = Wit.shared
        Group {
            if wit.isReady {
                Form {
                    connection
                    models
                    Section {
                        NavigationLink { WitSkillSettings() } label: { LabeledContent("Compétences", value: ReaderWords.count(wit.skills.count { $0.enabled }, "active", "actives")) }
                        ForEach(tools, id: \.id) { t in
                            NavigationLink { WitToolSettings(server: t, host: host(t.url)) { Task { await loadTools() } } } label: {
                                LabeledContent(tools.count > 1 ? "Outils de \(t.name)" : "Outils", value: t.error.isEmpty ? "\(t.tools.count)" : "Injoignables")
                            }
                        }
                    } footer: { Text("Les compétences changent vos textes. Les outils cherchent dans votre archive, vos discussions et vos contacts.") }
                    Section {
                        NavigationLink { WitMaskingSettings() } label: { LabeledContent("Masquage", value: draft.value.masking ? "Activé" : "Désactivé") }
                    } footer: { Text("Remplace les clés, les numéros et les codes avant tout envoi au modèle.") }
                    automatic
                    if server?.url.isEmpty == false { Section { Button("Déconnecter Wit", role: .destructive) { asksForget = true } } }
                }
            } else { WitSetup() }
        }
        .task { await load() }
        .failureAlert($failure)
        .confirmationDialog("Déconnecter Wit ?", isPresented: $asksForget, titleVisibility: .visible) {
            Button("Déconnecter Wit", role: .destructive) { forget() }
        } message: { Text("Cet \(PairingUI.device) oublie le serveur et sa clé. Vos conversations restent. Pour revenir, scannez à nouveau le code du Mac.") }
    }

    // MARK: Sections

    @ViewBuilder private var connection: some View {
        if let server, !server.url.isEmpty {
            Section {
                LabeledContent("Serveur") { Text(verbatim: host(server.url)).lineLimit(1).truncationMode(.middle).textSelection(.enabled) }
                Button { check() } label: {
                    HStack {
                        Text("Tester la connexion")
                        Spacer()
                        switch state {
                        case .running: ProgressView()
                        case .works: Label("Wit répond", systemImage: "checkmark.circle.fill").foregroundStyle(.green)
                        case .fails: Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                        case .none: EmptyView()
                        }
                    }
                }
                .disabled(state == .running)
            } header: { Text("Connexion") } footer: {
                if case .fails(let why) = state { Text(verbatim: why) } else { Text("Vos questions, et les e-mails qu'elles demandent de lire, partent vers ce serveur, qui les passe au modèle choisi.") }
            }
        }
    }

    @ViewBuilder private var models: some View {
        if let server, !server.models.isEmpty {
            Section {
                Picker("Modèle", selection: Binding { server.defaultModel } set: { new in choose { $0.defaultModel = new } }) { options(server.models) }
                Picker("Petit modèle", selection: Binding { server.smallModel.isEmpty ? server.defaultModel : server.smallModel } set: { new in choose { $0.smallModel = new } }) { options(server.models) }
            } header: { Text("Modèles") } footer: { Text("Le petit modèle fait les résumés, les traductions et les réponses proposées : il est plus rapide.") }
        }
    }

    private func options(_ models: [String]) -> some View { ForEach(models, id: \.self) { Text(verbatim: Wit.name(ofModel: $0)).tag($0) } }

    /// The server keeps the choice, and the engine's settings follow it.
    private func choose(_ edit: (inout WitServer) -> Void) {
        guard let before = server else { return }
        var now = before
        edit(&now)
        server = now
        Task {
            do { try await model.engine.saveWitServer(now); server = try await model.engine.witServer() } catch { (server, failure) = (before, WitWords.sentence(error)) }
        }
    }

    /// Off until the user wants them; each says what leaves the device.
    private var automatic: some View {
        Section {
            toggle("Résumer à l'ouverture", "Chaque conversation que vous ouvrez part en entier vers le modèle.",
                   Binding { ["open", "arrive"].contains(draft.value.summaryMode) } set: { on in draft.change { $0.summaryMode = on ? "open" : "off" } })
            toggle("Proposer des réponses à l'ouverture", "Chaque conversation que vous ouvrez part vers le modèle.", draft.binding(\.quickReplies))
            toggle("Étiqueter les nouveaux e-mails", "Chaque e-mail reçu part vers le modèle.", draft.binding(\.autoLabel))
            toggle("Chercher les arnaques", "Les e-mails dont l'expéditeur n'est pas vérifié partent vers le modèle.", draft.binding(\.securityAI))
        } header: { Text("Automatique") } footer: { Text("Tout est désactivé au départ : Wit ne fait rien sans que vous le demandiez.") }
    }

    private func toggle(_ title: LocalizedStringKey, _ about: LocalizedStringKey, _ on: Binding<Bool>) -> some View {
        Toggle(isOn: on) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                Text(about).font(.footnote).foregroundStyle(.secondary)
            }
        }
    }

    // MARK: Calls

    private func host(_ url: String) -> String { URL(string: url)?.host() ?? url }

    private func load() async {
        #if DEBUG
        if Wit.shared.isDemo { (server, tools, state) = (WitDemo.server, [WitDemo.tools], .works); return }
        #endif
        await Wit.shared.loadChoices()
        do { server = try await model.engine.witServer() } catch { failure = WitWords.sentence(error) }
        await loadTools()
    }

    private func loadTools() async { tools = (try? await model.engine.listMCPServers())?.filter(\.granted) ?? tools }

    private func check() {
        state = .running
        Task {
            do {
                server = try await model.engine.askWitServer()
                state = .works
                AccessibilityNotification.Announcement("Wit répond").post()
                await Wit.shared.loadChoices()
                await loadTools()
            } catch { state = .fails(WitWords.sentence(error)) }
        }
    }

    private func forget() {
        Task { do { try await model.engine.saveWitServer(WitServer()); await load() } catch { failure = WitWords.sentence(error) } }
    }
}

private struct WitSkillSettings: View {
    @Environment(AppModel.self) private var model
    @State private var failure = ""

    var body: some View {
        let skills = Wit.shared.skills
        Form {
            section("Écrire", skills.filter { $0.output == "replace-draft" })
            section("Lire", skills.filter { $0.ui && $0.output != "replace-draft" && $0.output != "wit" })
            section("Dans une question", skills.filter { !$0.ui || $0.output == "wit" })
        }
        .navigationTitle("Compétences").navigationBarTitleDisplayMode(.inline)
        .task { await Wit.shared.loadChoices() }
        .failureAlert($failure)
    }

    @ViewBuilder private func section(_ title: LocalizedStringKey, _ skills: [Core.SkillInfo]) -> some View {
        if !skills.isEmpty {
            Section(title) {
                ForEach(skills, id: \.name) { skill in
                    Toggle(isOn: Binding { skill.enabled } set: { set(skill, $0) }) {
                        Label {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(verbatim: WitSkills.name(skill))
                                // The built-in ones are described for the model, in English.
                                if !skill.error.isEmpty { Text("Cette compétence est illisible.").font(.footnote).foregroundStyle(.orange) } else if !skill.builtin { Text(verbatim: skill.description).font(.footnote).foregroundStyle(.secondary).lineLimit(3) }
                            }
                        } icon: { Image(systemName: WitSkills.symbol(skill)) }
                    }
                }
            }
        }
    }

    private func set(_ skill: Core.SkillInfo, _ on: Bool) {
        Task {
            do { try await model.engine.setSkillEnabled(name: skill.name, enabled: on) } catch { failure = WitWords.sentence(error) }
            await Wit.shared.loadChoices()
        }
    }
}

/// The tools of a server, and which of them answer without asking.
private struct WitToolSettings: View {
    @State var server: Core.MCPServer
    let host: String
    let changed: () -> Void
    @Environment(AppModel.self) private var model
    @State private var failure = ""

    var body: some View {
        Form {
            if !server.error.isEmpty { Section { Label("Ces outils sont injoignables pour l'instant.", systemImage: "exclamationmark.triangle").foregroundStyle(.orange) } }
            Section {
                ForEach(server.tools, id: \.name) { tool in
                    Toggle(isOn: Binding { tool.trusted } set: { trust(tool, $0) }) { Label(WitWords.name(tool.name), systemImage: WitWords.symbol(tool.name)) }
                }
            } header: { Text("Sans demander") } footer: {
                Text("Ce que Wit cherche part vers \(host). Un outil activé ici répond sans votre accord ; pour les autres, Wit vous demande à chaque fois.")
            }
        }
        .navigationTitle("Outils").navigationBarTitleDisplayMode(.inline)
        .failureAlert($failure)
    }

    private func trust(_ tool: Core.MCPTool, _ on: Bool) {
        if let i = server.tools.firstIndex(where: { $0.name == tool.name }) { server.tools[i].trusted = on }
        Task {
            do { try await model.engine.setMCPToolTrusted(id: server.id, tool: tool.name, trusted: on) } catch { failure = WitWords.sentence(error) }
            if let now = try? await model.engine.listMCPServers().first(where: { $0.id == server.id }) { server = now }
            changed()
        }
    }
}

/// What is taken out of a request before it leaves, and what was.
private struct WitMaskingSettings: View {
    @Environment(AppModel.self) private var model
    @Environment(SettingsDraft.self) private var draft
    @State private var word = ""
    @State private var sample = ""
    @State private var masked = ""

    private typealias Category = (title: String, about: String, key: WritableKeyPath<Core.MaskCategories, Core.MaskCategory> & Sendable)
    /// Those that this device can find: the two others need a model of the computer.
    private static let categories: [Category] = [
        ("Clés et mots de passe", "Clés d'API, jetons, mots de passe", \.secrets), ("Numéros d'identité et bancaires", "Cartes, passeports, IBAN", \.ids),
        ("Codes à usage unique", "Codes et liens de connexion", \.codes), ("Numéros de téléphone", "", \.phones),
        ("Adresses e-mail", "Le nom avant le @ ; le domaine reste", \.emails), ("Noms", "Ceux des expéditeurs et des destinataires", \.names),
    ]

    var body: some View {
        Form {
            Section {
                Toggle("Masquer avant l'envoi", isOn: draft.binding(\.masking))
            } footer: { Text("Le modèle reçoit un mot de remplacement, et la réponse vous revient avec la vraie valeur.") }
            if draft.value.masking {
                Section("Ce qui est masqué") { ForEach(Self.categories, id: \.title) { category($0) } }
                words
                Section {
                    TextField("Collez un texte", text: $sample, axis: .vertical).lineLimit(2...6)
                    if !masked.isEmpty, !sample.isEmpty { Text(verbatim: masked).font(.callout.monospaced()).textSelection(.enabled) }
                } header: { Text("Essayer") } footer: { Text("Ce texte n'est ni envoyé ni gardé.") }
            }
            Section { NavigationLink("Journal") { WitMaskingLog() } }
        }
        .navigationTitle("Masquage").navigationBarTitleDisplayMode(.inline)
        .task(id: [sample, String(describing: draft.value.maskCategories), draft.value.maskWords.joined(separator: "\n")]) {
            try? await Task.sleep(for: .milliseconds(300))
            guard !Task.isCancelled, !sample.isEmpty, let text = try? await model.engine.previewMasking(st: draft.value, text: sample), !Task.isCancelled else { return }
            masked = text
        }
    }

    private func category(_ c: Category) -> some View {
        let now = draft.value.maskCategories[keyPath: c.key], key = c.key
        return Picker(selection: Binding { now.on ? now.action.isEmpty ? "mask" : now.action : "" } set: { new in
            draft.change { $0.maskCategories[keyPath: key].on = !new.isEmpty; if !new.isEmpty { $0.maskCategories[keyPath: key].action = new } }
        }) {
            Text("Masquer").tag("mask")
            Text("Avertir").tag("warn")
            Text("Bloquer l'envoi").tag("block")
            Text("Laisser").tag("")
        } label: {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: c.title)
                if !c.about.isEmpty { Text(verbatim: c.about).font(.footnote).foregroundStyle(.secondary) }
            }
        }
    }

    private var words: some View {
        Section {
            ForEach(draft.value.maskWords, id: \.self) { Text(verbatim: $0) }.onDelete { rows in draft.change { $0.maskWords.remove(atOffsets: rows) } }
            HStack {
                TextField("Ajouter un mot", text: $word).onSubmit(add).submitLabel(.done)
                if !word.isEmpty { Button("Ajouter", action: add) }
            }
        } header: { Text("Vos mots") } footer: { Text("Un nom de projet, un numéro de client : ce que le modèle ne doit jamais lire.") }
    }

    private func add() {
        let new = word.trimmingCharacters(in: .whitespacesAndNewlines)
        word = ""
        if !new.isEmpty, !draft.value.maskWords.contains(new) { draft.change { $0.maskWords.append(new) } }
    }
}

/// The values found in what was sent: never the values, only what they were.
private struct WitMaskingLog: View {
    @Environment(AppModel.self) private var model
    @State private var records: [Core.MaskRecord]?
    @State private var asks = false
    @State private var failure = ""

    var body: some View {
        List {
            ForEach(requests, id: \.id) { r in
                Section {
                    ForEach(r.records.indices, id: \.self) { i in row(r.records[i]) }
                } header: { Text(verbatim: "\(Self.feature(r.records[0].feature)) · \(ReaderWords.long(r.records[0].at.date))") }
            }
        }
        .overlay { if let records { if records.isEmpty { ContentUnavailableView("Rien ces 30 derniers jours", systemImage: "eye.slash", description: Text("Les valeurs masquées avant un envoi sont notées ici, sans leur contenu.")) } } else { ProgressView() } }
        .navigationTitle("Journal").navigationBarTitleDisplayMode(.inline)
        .toolbar { Button("Effacer", role: .destructive) { asks = true }.disabled(records?.isEmpty != false) }
        .confirmationDialog("Effacer le journal ?", isPresented: $asks, titleVisibility: .visible) {
            Button("Effacer le journal", role: .destructive) { Task { do { try await model.engine.clearMaskingLog(); records = [] } catch { failure = WitWords.sentence(error) } } }
        }
        .task { do { records = try await model.engine.maskingLog() } catch { (records, failure) = ([], WitWords.sentence(error)) } }
        .failureAlert($failure)
    }

    private struct Request { var id: String; var records: [Core.MaskRecord] }
    /// The values of one request together; the newest first, as the engine gives them.
    private var requests: [Request] {
        (records ?? []).prefix(500).reduce(into: []) { out, r in
            if let last = out.last?.records.first, last.request == r.request, r.request != 0 { out[out.count - 1].records.append(r) } else { out.append(Request(id: "\(r.request)-\(out.count)", records: [r])) }
        }
    }

    private func row(_ r: Core.MaskRecord) -> some View {
        LabeledContent {
            Text(verbatim: ["mask": "Masqué", "warn": "Envoyé tel quel", "block": "Envoi bloqué"][r.action] ?? r.action).foregroundStyle(r.action == "mask" ? .secondary : Color.orange)
        } label: {
            Text(verbatim: Self.categories[r.category] ?? "Vos mots")
            Text(verbatim: r.first.isEmpty ? "\(r.len) caractères" : "\(r.first)…, \(r.len) caractères")
        }
    }

    private static let categories = ["secrets": "Clé ou mot de passe", "ids": "Numéro d'identité ou bancaire", "codes": "Code à usage unique", "phones": "Téléphone", "emails": "Adresse e-mail", "names": "Nom", "addresses": "Adresse postale", "accounts": "Compte"]
    private static func feature(_ f: String) -> String {
        ["wit": "Question à Wit", "compose": "Rédaction", "skill": "Résumé", "quick_replies": "Réponses proposées", "translate": "Traduction", "labels": "Étiquettes", "compact": "Mémoire de la conversation"][f] ?? "Autre"
    }
}
