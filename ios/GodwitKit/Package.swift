// swift-tools-version: 6.2
import PackageDescription

// What the app knows of the engine, without the engine: its types, its calls and
// the JSON-RPC client. No UIKit, so its tests also run on Linux and macOS.
let package = Package(
    name: "GodwitKit",
    platforms: [.iOS(.v26), .macOS(.v15)],
    products: [.library(name: "GodwitKit", targets: ["GodwitKit"])],
    targets: [
        .target(name: "GodwitKit"),
        .testTarget(name: "GodwitKitTests", dependencies: ["GodwitKit"], exclude: ["Fixtures"]),
    ]
)
