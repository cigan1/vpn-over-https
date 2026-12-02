// swift-tools-version: 5.9
import PackageDescription

let package = Package(
    name: "VPNWidget",
    platforms: [.macOS(.v14)],
    products: [
        .executable(name: "VPNWidgetApp", targets: ["VPNWidgetApp"]),
        .library(name: "VPNWidgetCore", targets: ["VPNWidgetCore"]),
    ],
    targets: [
        .target(name: "VPNWidgetCore"),
        .executableTarget(
            name: "VPNWidgetApp",
            dependencies: ["VPNWidgetCore"]
        ),
    ]
)
