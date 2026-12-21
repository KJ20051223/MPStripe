import CoreLocation
import MPStripeCore
import Network
import SwiftUI

final class NetworkWatch: ObservableObject {
    private let monitor = NWPathMonitor()
    private let queue = DispatchQueue(label: "org.mpstripe.netwatch")
    private var lastKey = ""

    func start() {
        monitor.pathUpdateHandler = { [weak self] path in
            guard let self else { return }
            let key = "\(path.status)-\(path.usesInterfaceType(.wifi))-\(path.usesInterfaceType(.cellular))"
            if !self.lastKey.isEmpty && self.lastKey != key && path.status == .satisfied {
                MobileReconnectDashboard()
            }
            self.lastKey = key
        }
        monitor.start(queue: queue)
    }
}

@main
struct MPStripeApp: App {
    @Environment(\.scenePhase) private var scenePhase
    @StateObject private var pipKeepAlive = PiPKeepAlive()
    @StateObject private var keepAlive = SilentAudioKeepAlive()
    @StateObject private var locKeepAlive = LocationKeepAlive()
    @StateObject private var netWatch = NetworkWatch()
    @State private var ready = false
    @State private var inBackground = false
    @State private var errText = ""

    private var locColor: Color {
        if !locKeepAlive.isEnabled { return .gray }
        return locKeepAlive.authStatus == .authorizedAlways ? .green : (locKeepAlive.isActive ? .teal : .orange)
    }

    var body: some Scene {
        WindowGroup {
            VStack(spacing: 0) {
                VStack(spacing: 6) {
                    HStack(spacing: 8) {
                        PiPPreviewView(hostView: pipKeepAlive.hostView)
                            .frame(width: 72, height: 22)
                            .cornerRadius(5)
                            .overlay(RoundedRectangle(cornerRadius: 5).stroke(Color.white.opacity(0.15), lineWidth: 1))
                        Circle()
                            .fill(!pipKeepAlive.isEnabled ? Color.gray : (pipKeepAlive.isActive ? Color.green : (pipKeepAlive.isPossible ? Color.teal : Color.orange)))
                            .frame(width: 7, height: 7)
                        Text(pipKeepAlive.isActive ? "画中画保活中" : (pipKeepAlive.isEnabled ? "画中画保活" : "画中画已关"))
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundColor(.white)
                        if pipKeepAlive.isSupported {
                            Button(pipKeepAlive.isActive ? "收回" : "弹小窗") { pipKeepAlive.togglePiP() }
                                .font(.system(size: 11, weight: .semibold))
                                .padding(.horizontal, 8)
                                .padding(.vertical, 3)
                                .background(Color.blue.opacity(0.45))
                                .foregroundColor(.white)
                                .cornerRadius(6)
                        }
                        Spacer()
                        Toggle("", isOn: $pipKeepAlive.isEnabled).labelsHidden().tint(.green)
                    }
                    HStack(spacing: 10) {
                        HStack(spacing: 5) {
                            Circle().fill(!keepAlive.isEnabled ? Color.gray : (keepAlive.isPlaying ? Color.green : Color.orange)).frame(width: 7, height: 7)
                            Text("静音").font(.system(size: 11, weight: .medium)).foregroundColor(.white.opacity(0.85))
                            Toggle("", isOn: $keepAlive.isEnabled).labelsHidden().tint(.green).scaleEffect(0.8)
                        }
                        HStack(spacing: 5) {
                            Circle().fill(locColor).frame(width: 7, height: 7)
                            Text("定位").font(.system(size: 11, weight: .medium)).foregroundColor(.white.opacity(0.85))
                            Toggle("", isOn: $locKeepAlive.isEnabled).labelsHidden().tint(.green).scaleEffect(0.8)
                        }
                        if locKeepAlive.isEnabled && locKeepAlive.authStatus != .authorizedAlways {
                            Button("改始终") { locKeepAlive.openSettings() }
                                .font(.system(size: 10, weight: .semibold))
                                .padding(.horizontal, 6).padding(.vertical, 2)
                                .background(Color.orange.opacity(0.35)).foregroundColor(.white).cornerRadius(5)
                        }
                        Spacer()
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(Color(red: 17/255, green: 26/255, blue: 46/255))

                if ready && !inBackground, let url = URL(string: "http://127.0.0.1:28080/") {
                    WebConsoleView(url: url)
                        .ignoresSafeArea(edges: .bottom)
                } else {
                    VStack(spacing: 12) {
                        ProgressView().tint(.white)
                        Text(inBackground ? "后台低内存运行中..." : (errText.isEmpty ? "正在启动 MPStripe 核心..." : errText))
                            .font(.footnote)
                            .foregroundColor(.gray)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Color(red: 11/255, green: 17/255, blue: 32/255))
                }
            }
            .preferredColorScheme(.dark)
            .onAppear {
                netWatch.start()
                keepAlive.ensurePlaying()
                locKeepAlive.ensureRunning()
                let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first!
                let cfgPath = docs.appendingPathComponent("config.json").path
                let err = MobileStartDashboard("127.0.0.1:28080", cfgPath)
                if !err.isEmpty {
                    errText = err
                } else {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.35) {
                        ready = true
                        if pipKeepAlive.isEnabled { pipKeepAlive.ensureStarted() }
                    }
                }
            }
            .onChange(of: scenePhase) { phase in
                if phase == .background {
                    inBackground = true
                    MobileSetBackgroundMode(true)
                    keepAlive.beginBackgroundTransition()
                    locKeepAlive.ensureRunning()
                } else if phase == .active {
                    inBackground = false
                    MobileSetBackgroundMode(false)
                    keepAlive.ensurePlaying()
                    locKeepAlive.ensureRunning()
                    if pipKeepAlive.isEnabled { pipKeepAlive.ensureStarted() }
                } else if phase == .inactive {
                    keepAlive.ensurePlaying()
                    if pipKeepAlive.isEnabled { pipKeepAlive.ensureStarted() }
                }
            }
        }
    }
}
