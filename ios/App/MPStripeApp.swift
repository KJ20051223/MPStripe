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
    @StateObject private var netWatch = NetworkWatch()
    @State private var ready = false
    @State private var errText = ""

    var body: some Scene {
        WindowGroup {
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    Circle()
                        .fill(!keepAlive.isEnabled ? Color.gray : (keepAlive.isPlaying ? Color.green : Color.orange))
                        .frame(width: 8, height: 8)
                    Text(!keepAlive.isEnabled
                         ? "iOS 后台静音保活（已关闭）"
                         : (keepAlive.isPlaying ? "iOS 后台静音保活（运行中）" : "iOS 后台静音保活（待激活）"))
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundColor(.white)
                    Spacer()
                    Toggle("", isOn: $keepAlive.isEnabled)
                        .labelsHidden()
                        .tint(.green)
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 8)
                .background(Color(red: 17/255, green: 26/255, blue: 46/255))

                if ready, let url = URL(string: "http://127.0.0.1:28080/") {
                    WebConsoleView(url: url)
                        .ignoresSafeArea(edges: .bottom)
                } else {
                    VStack(spacing: 12) {
                        ProgressView().tint(.white)
                        Text(errText.isEmpty ? "正在启动 MPStripe 核心..." : errText)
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
                    keepAlive.beginBackgroundTransition()
                } else if phase == .inactive || phase == .active {
                    keepAlive.ensurePlaying()
                }
            }
        }
    }
}
