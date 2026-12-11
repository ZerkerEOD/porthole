import Flutter
import UIKit

@main
@objc class AppDelegate: FlutterAppDelegate, FlutterImplicitEngineDelegate {
  override func application(
    _ application: UIApplication,
    didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]?
  ) -> Bool {
    return super.application(application, didFinishLaunchingWithOptions: launchOptions)
  }

  func didInitializeImplicitFlutterEngine(_ engineBridge: FlutterImplicitEngineBridge) {
    GeneratedPluginRegistrant.register(with: engineBridge.pluginRegistry)

    // lib/push_ext.dart hands over the push keys and the "Show session names"
    // choice; they go where the notification service extension can read them.
    let channel = FlutterMethodChannel(
      name: "porthole/push_extension",
      binaryMessenger: engineBridge.applicationRegistrar.messenger())
    channel.setMethodCallHandler { call, result in
      guard call.method == "sync" else {
        result(FlutterMethodNotImplemented)
        return
      }
      let args = call.arguments as? [String: Any]
      let shared = PushShared(
        keys: args?["keys"] as? [String] ?? [],
        names: args?["names"] as? Bool ?? true)
      let status = PushSharedStore.write(shared)
      if status == errSecSuccess {
        result(nil)
      } else {
        result(FlutterError(code: "keychain", message: "status \(status)", details: nil))
      }
    }
  }
}
