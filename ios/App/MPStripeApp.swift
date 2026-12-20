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
    @StateObject private var keepAlive = SilentAudioKeepAlive()
    @StateObject private var locKeepAlive = LocationKeepAlive()
    @StateObject private var netWatch = NetworkWatch()
    @State private var ready = false
    @State private var inBackground = false
    @State private var errText = ""

    private var locLabel: String {
        if !locKeepAlive.isEnabled { return "超强防杀（关闭）" }
        switch locKeepAlive.authStatus {
        case .authorizedAlways: return "超强防杀（常驻）"
        case .authorizedWhenInUse: return "超强防杀（改始终）"
        case .denied, .restricted: return "超强防杀（去授权）"
        default: return "超强防杀（待授权）"
        }
    }

    private var locColor: Color {
        if !locKeepAlive.isEnabled { return .gray }
        return locKeepAlive.authStatus == .authorizedAlways ? .green : (locKeepAlive.isActive ? .teal : .orange)
    }

    var body: some Scene {
        WindowGroup {
            VStack(spacing: 0) {
                VStack(spacing: 6) {
                    HStack(spacing: 8) {
                        Circle()
                            .fill(!keepAlive.isEnabled ? Color.gray : (keepAlive.isPlaying ? Color.green : Color.orange))
                            .frame(width: 8, height: 8)
                        Text(!keepAlive.isEnabled
                             ? "静音保活（已关闭）"
                             : (keepAlive.isPlaying ? "静音保活（运行中）" : "静音保活（待激活）"))
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundColor(.white)
                        Spacer()
                        Toggle("", isOn: $keepAlive.isEnabled)
                            .labelsHidden()
                            .tint(.green)
                    }
                    HStack(spacing: 8) {
                        Circle().fill(locColor).frame(width: 8, height: 8)
                        Text(locLabel)
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundColor(.white)
                        if locKeepAlive.isEnabled && locKeepAlive.authStatus != .authorizedAlways {
                            Button("设置") { locKeepAlive.openSettings() }
                                .font(.system(size: 11, weight: .semibold))
                                .padding(.horizontal, 8)
                                .padding(.vertical, 2)
                                .background(Color.blue.opacity(0.35))
                                .foregroundColor(.white)
                                .cornerRadius(6)
                        }
                        Spacer()
                        Toggle("", isOn: $locKeepAlive.isEnabled)
                            .labelsHidden()
                            .tint(.green)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 7)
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
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) { ready = true }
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
                } else if phase == .inactive {
                    keepAlive.ensurePlaying()
                }
            }
        }
    }
}
