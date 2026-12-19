import MPStripeCore
import SwiftUI

@main
struct MPStripeApp: App {
    @StateObject private var keepAlive = SilentAudioKeepAlive()
    @State private var ready = false
    @State private var errText = ""

    var body: some Scene {
        WindowGroup {
            VStack(spacing: 0) {
                HStack(spacing: 10) {
                    Circle()
                        .fill(keepAlive.isEnabled ? Color.green : Color.gray)
                        .frame(width: 8, height: 8)
                    Text("iOS 后台静音保活")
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
                let docs = FileManager.default.urls(for: .documentDirectory, in: .userDomainMask).first!
                let cfgPath = docs.appendingPathComponent("config.json").path
                let err = MobileStartDashboard("127.0.0.1:28080", cfgPath)
                if !err.isEmpty {
                    errText = err
                } else {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.35) {
                        ready = true
                    }
                }
            }
        }
    }
}
