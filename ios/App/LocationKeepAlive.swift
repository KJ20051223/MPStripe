import CoreLocation
import Foundation
import UIKit

/// Uses 3km coarse cell/Wi-Fi location updates (no GPS radio) so iOS keeps the app
/// alive permanently in background even when other apps take exclusive audio focus.
final class LocationKeepAlive: NSObject, ObservableObject, CLLocationManagerDelegate {
    @Published var isEnabled: Bool {
        didSet {
            UserDefaults.standard.set(isEnabled, forKey: "mpstripe_loc_keepalive")
            isEnabled ? start() : stop()
        }
    }
    @Published private(set) var isActive = false
    @Published private(set) var authStatus: CLAuthorizationStatus

    private let manager = CLLocationManager()

    override init() {
        let saved = UserDefaults.standard.object(forKey: "mpstripe_loc_keepalive") as? Bool ?? true
        self.isEnabled = saved
        self.authStatus = .notDetermined
        super.init()
        self.authStatus = manager.authorizationStatus
        manager.delegate = self
        manager.desiredAccuracy = kCLLocationAccuracyHundredMeters
        manager.distanceFilter = kCLDistanceFilterNone
        manager.pausesLocationUpdatesAutomatically = false
        manager.allowsBackgroundLocationUpdates = true
        manager.showsBackgroundLocationIndicator = false
        if saved { start() }
    }

    func start() {
        guard isEnabled else { return }
        authStatus = manager.authorizationStatus
        switch authStatus {
        case .notDetermined:
            manager.requestWhenInUseAuthorization()
        case .authorizedWhenInUse:
            manager.requestAlwaysAuthorization()
            activateUpdates(always: false)
        case .authorizedAlways:
            activateUpdates(always: true)
        default:
            isActive = false
        }
    }

    func ensureRunning() {
        guard isEnabled else { return }
        if !isActive { start() }
    }

    func stop() {
        manager.stopUpdatingLocation()
        manager.stopMonitoringSignificantLocationChanges()
        isActive = false
    }

    func openSettings() {
        if let url = URL(string: UIApplication.openSettingsURLString) {
            UIApplication.shared.open(url)
        }
    }

    private func activateUpdates(always: Bool) {
        manager.allowsBackgroundLocationUpdates = true
        manager.pausesLocationUpdatesAutomatically = false
        manager.showsBackgroundLocationIndicator = false
        manager.startUpdatingLocation()
        if always { manager.startMonitoringSignificantLocationChanges() }
        isActive = true
    }

    func locationManagerDidChangeAuthorization(_ manager: CLLocationManager) {
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            self.authStatus = manager.authorizationStatus
            if self.isEnabled { self.start() }
        }
    }

    func locationManager(_ manager: CLLocationManager, didUpdateLocations locations: [CLLocation]) {}
    func locationManager(_ manager: CLLocationManager, didFailWithError error: Error) {}
}
