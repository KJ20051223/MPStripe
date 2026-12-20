import SwiftUI
import UIKit
import WebKit

struct WebConsoleView: UIViewRepresentable {
    let url: URL

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> WKWebView {
        let cfg = WKWebViewConfiguration()
        cfg.userContentController.add(context.coordinator, name: "iosCopy")
        let web = WKWebView(frame: .zero, configuration: cfg)
        web.isOpaque = false
        web.backgroundColor = UIColor(red: 11/255, green: 17/255, blue: 32/255, alpha: 1)
        web.scrollView.backgroundColor = web.backgroundColor
        web.uiDelegate = context.coordinator
        web.load(URLRequest(url: url))
        return web
    }

    func updateUIView(_ uiView: WKWebView, context: Context) {}

    static func dismantleUIView(_ uiView: WKWebView, coordinator: Coordinator) {
        uiView.stopLoading()
        uiView.uiDelegate = nil
        uiView.configuration.userContentController.removeScriptMessageHandler(forName: "iosCopy")
    }

    final class Coordinator: NSObject, WKUIDelegate, WKScriptMessageHandler {
        func userContentController(_ ucc: WKUserContentController, didReceive message: WKScriptMessage) {
            if message.name == "iosCopy", let text = message.body as? String {
                UIPasteboard.general.string = text
            }
        }

        private func topController() -> UIViewController? {
            let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
            let root = scenes.first?.windows.first(where: { $0.isKeyWindow })?.rootViewController
            var top = root
            while let next = top?.presentedViewController { top = next }
            return top
        }

        func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                     initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
            let ac = UIAlertController(title: "MPStripe", message: message, preferredStyle: .alert)
            ac.addAction(UIAlertAction(title: "确定", style: .default) { _ in completionHandler() })
            topController()?.present(ac, animated: true) ?? completionHandler()
        }

        func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                     initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
            let ac = UIAlertController(title: "MPStripe", message: message, preferredStyle: .alert)
            ac.addAction(UIAlertAction(title: "取消", style: .cancel) { _ in completionHandler(false) })
            ac.addAction(UIAlertAction(title: "确定", style: .destructive) { _ in completionHandler(true) })
            topController()?.present(ac, animated: true) ?? completionHandler(false)
        }

        func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String,
                     defaultText: String?, initiatedByFrame frame: WKFrameInfo,
                     completionHandler: @escaping (String?) -> Void) {
            let ac = UIAlertController(title: "MPStripe", message: prompt, preferredStyle: .alert)
            ac.addTextField { tf in
                if let def = defaultText, !def.isEmpty {
                    tf.text = def
                } else if let clip = UIPasteboard.general.string?.trimmingCharacters(in: .whitespacesAndNewlines),
                          clip.hasPrefix("mpstripe://") || clip.hasPrefix("{") {
                    tf.text = clip
                }
            }
            ac.addAction(UIAlertAction(title: "取消", style: .cancel) { _ in completionHandler(nil) })
            ac.addAction(UIAlertAction(title: "确定", style: .default) { _ in
                completionHandler(ac.textFields?.first?.text)
            })
            topController()?.present(ac, animated: true) ?? completionHandler(nil)
        }
    }
}
