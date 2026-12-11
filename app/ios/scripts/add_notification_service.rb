#!/usr/bin/env ruby
# Adds the NotificationService app extension target to Runner.xcodeproj.
#
# It was run once and its result is committed; it is kept so the change to
# the project file can be read and repeated (for example after `flutter
# create` rewrote the project). It stops when the target is already there.
#
#   gem install xcodeproj && ruby app/ios/scripts/add_notification_service.rb
require "xcodeproj"

NAME = "NotificationService"
BUNDLE_ID = "io.zerkersec.porthole.NotificationService"
IOS = "15.0"

project = Xcodeproj::Project.open(File.expand_path("../Runner.xcodeproj", __dir__))
abort "#{NAME} is already a target" if project.targets.any? { |t| t.name == NAME }
runner = project.targets.find { |t| t.name == "Runner" } or abort "no Runner target"

target = project.new_target(:app_extension, NAME, :ios, IOS, nil, :swift)

shared = project.main_group.new_group("Shared", "Shared")
shared_refs = %w[PushEnvelope.swift PushNotice.swift NoticeText.swift PushShared.swift].to_h { |f| [f, shared.new_file(f)] }
group = project.main_group.new_group(NAME, NAME)
service = group.new_file("NotificationService.swift")
group.new_file("Info.plist")
group.new_file("NotificationService.entitlements")
xcconfig = group.new_file("NotificationService.xcconfig")

target.add_file_references(shared_refs.values + [service])
# The app only writes what the extension reads.
runner.add_file_references([shared_refs["PushShared.swift"]])

target.build_configurations.each do |config|
  config.base_configuration_reference = xcconfig
  config.build_settings.merge!(
    "PRODUCT_BUNDLE_IDENTIFIER" => BUNDLE_ID,
    "PRODUCT_NAME" => "$(TARGET_NAME)",
    "INFOPLIST_FILE" => "#{NAME}/Info.plist",
    "GENERATE_INFOPLIST_FILE" => "NO",
    "CODE_SIGN_ENTITLEMENTS" => "#{NAME}/#{NAME}.entitlements",
    "IPHONEOS_DEPLOYMENT_TARGET" => IOS,
    "SWIFT_VERSION" => "5.0",
    "TARGETED_DEVICE_FAMILY" => "1,2",
    "CURRENT_PROJECT_VERSION" => "$(FLUTTER_BUILD_NUMBER)",
    "MARKETING_VERSION" => "$(FLUTTER_BUILD_NAME)",
    "SKIP_INSTALL" => "YES",
    "ENABLE_BITCODE" => "NO",
    "APPLICATION_EXTENSION_API_ONLY" => "YES",
    "LD_RUNPATH_SEARCH_PATHS" => ["$(inherited)", "@executable_path/Frameworks", "@executable_path/../../Frameworks"],
  )
end

runner.add_dependency(target)
embed = runner.new_copy_files_build_phase("Embed Foundation Extensions")
embed.symbol_dst_subfolder_spec = :plug_ins
embed.add_file_reference(target.product_reference).settings = { "ATTRIBUTES" => ["RemoveHeadersOnCopy"] }
# Before Flutter's "Thin Binary" script phase, or Xcode reports a build cycle.
thin = runner.build_phases.find { |p| p.respond_to?(:name) && p.name == "Thin Binary" } or abort "no Thin Binary phase"
runner.build_phases.move(embed, runner.build_phases.index(thin))

project.save
puts "added #{NAME} (#{BUNDLE_ID})"
