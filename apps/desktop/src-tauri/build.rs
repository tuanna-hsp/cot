fn main() {
    // Listing the commands makes each of them need a permission.
    let commands = tauri_build::AppManifest::new().commands(&["servers", "connect", "forget", "notify"]);
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(commands)).expect("tauri build");
}
