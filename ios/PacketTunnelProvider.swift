import NetworkExtension
import MPStripeCore // Generated via: gomobile bind -target=ios -o MPStripeCore.xcframework ./pkg/mobile

/// Minimal iOS NetworkExtension skeleton that boots the MPStripe 5-path Go core
/// inside the 50 MiB iOS PacketTunnel memory budget (~5-8 MiB RSS).
final class PacketTunnelProvider: NEPacketTunnelProvider {
    override func startTunnel(options: [String : NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        guard let cfg = (protocolConfiguration as? NETunnelProviderProtocol)?
            .providerConfiguration?["mpstripe_json"] as? String else {
            completionHandler(NSError(domain: "MPStripe", code: 1,
                userInfo: [NSLocalizedDescriptionKey: "Missing mpstripe_json config"]))
            return
        }
        var err: NSError?
        MPStripeCoreStart(cfg, &err)
        if let err = err {
            completionHandler(err)
            return
        }
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "127.0.0.1")
        let proxy = NEProxySettings()
        proxy.httpEnabled = false
        proxy.httpsEnabled = false
        // Expose local forward ports and optional SOCKS5 listener (e.g. 127.0.0.1:10808)
        settings.proxySettings = proxy
        setTunnelNetworkSettings(settings) { completionHandler($0) }
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        MPStripeCoreStop()
        completionHandler()
    }
}
