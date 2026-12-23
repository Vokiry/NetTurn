mod ipc;

use ipc::{ExitCfg, HostEditableConfig, IpcClient, ProviderCfg};
use qrcode::{Color, QrCode};
use slint::{ComponentHandle, Image, ModelRc, Rgb8Pixel, SharedPixelBuffer, SharedString, VecModel};
use std::path::PathBuf;
use std::process::{Child, Command};
use std::rc::Rc;
use std::sync::{Arc, Mutex};
use std::time::Duration;

slint::include_modules!();

fn format_uptime(secs: i64) -> String {
    let s = secs.max(0);
    let h = s / 3600;
    let m = (s % 3600) / 60;
    let sec = s % 60;
    format!("{:02}:{:02}:{:02}", h, m, sec)
}

fn format_bytes(b: i64) -> String {
    let b = b.max(0) as f64;
    if b >= 1024.0 * 1024.0 * 1024.0 {
        format!("{:.2} GiB", b / (1024.0 * 1024.0 * 1024.0))
    } else if b >= 1024.0 * 1024.0 {
        format!("{:.2} MiB", b / (1024.0 * 1024.0))
    } else if b >= 1024.0 {
        format!("{:.1} KiB", b / 1024.0)
    } else {
        format!("{} B", b as i64)
    }
}

fn render_qr_image(data: &str) -> Option<Image> {
    let code = QrCode::new(data.as_bytes()).ok()?;
    let width = code.width();
    let quiet = 2usize;
    let total = width + quiet * 2;
    let mut buf = SharedPixelBuffer::<Rgb8Pixel>::new(total as u32, total as u32);
    let slice = buf.make_mut_slice();

    for y in 0..total {
        for x in 0..total {
            let is_dark = x >= quiet
                && y >= quiet
                && x < width + quiet
                && y < width + quiet
                && code[(x - quiet, y - quiet)] == Color::Dark;
            let px = if is_dark {
                Rgb8Pixel::new(17, 17, 27) // #11111b Mocha Crust
            } else {
                Rgb8Pixel::new(255, 255, 255)
            };
            slice[y * total + x] = px;
        }
    }
    Some(Image::from_rgb8(buf))
}

fn find_host_binary() -> PathBuf {
    let bin_name = if cfg!(windows) {
        "netturn-host.exe"
    } else {
        "netturn-host"
    };

    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            let sibling = dir.join(bin_name);
            if sibling.exists() {
                return sibling;
            }
        }
    }

    PathBuf::from(bin_name)
}

fn load_config_into_ui(ui: &MainWindow) {
    let client = IpcClient::from_user_config();
    if let Ok(cfg) = client.get_config() {
        ui.set_cfg_use_upstream(cfg.exit.mode == "upstream");
        if !cfg.exit.upstream_addr.is_empty() {
            ui.set_cfg_upstream_addr(SharedString::from(cfg.exit.upstream_addr));
        }
        for p in cfg.providers {
            let first_link = p.links.first().cloned().unwrap_or_default();
            if p.kind == "vk-calls" {
                ui.set_cfg_vk_link(SharedString::from(first_link));
            } else if p.kind == "telemost" {
                ui.set_cfg_telemost_link(SharedString::from(first_link));
                ui.set_cfg_telemost_session(SharedString::from(p.session_id));
            }
        }
    }
}

fn refresh_ui_state(ui: &MainWindow, config_loaded: &mut bool) {
    let client = IpcClient::from_user_config();
    ui.set_ipc_addr(SharedString::from(client.addr()));

    match client.get_status() {
        Ok(st) => {
            ui.set_host_running(st.running);
            ui.set_ipc_addr(SharedString::from(st.ipc_addr));
            ui.set_host_name(SharedString::from(st.host_name));
            ui.set_exit_mode(SharedString::from(st.exit_mode.to_uppercase()));
            ui.set_active_provider(SharedString::from(if st.active_provider.is_empty() {
                "—".to_string()
            } else {
                st.active_provider
            }));
            ui.set_active_relay(SharedString::from(if st.active_relay.is_empty() {
                "—".to_string()
            } else {
                st.active_relay
            }));
            ui.set_tunnel_addr(SharedString::from(if st.tunnel_addr.is_empty() {
                "—".to_string()
            } else {
                st.tunnel_addr
            }));
            ui.set_active_streams(st.active_streams as i32);
            ui.set_traffic_text(SharedString::from(format!(
                "RX {} · TX {}",
                format_bytes(st.bytes_in),
                format_bytes(st.bytes_out)
            )));
            ui.set_device_count(st.device_count);
            ui.set_uptime_text(SharedString::from(format_uptime(st.uptime_seconds)));
            ui.set_last_error(SharedString::from(st.last_error));
            ui.set_status_note(SharedString::from("ONLINE · Headless-демон работает"));

            if !*config_loaded {
                load_config_into_ui(ui);
                *config_loaded = true;
            }

            if let Ok(devs) = client.list_devices() {
                let items: Vec<DeviceItem> = devs
                    .into_iter()
                    .map(|d| DeviceItem {
                        id: d.id.into(),
                        name: d.name.into(),
                        key_id: d.key_id.into(),
                        created_at: d.created_at.into(),
                        revoked: d.revoked,
                    })
                    .collect();
                ui.set_devices(ModelRc::new(VecModel::from(items)));
            }
        }
        Err(_) => {
            *config_loaded = false;
            ui.set_host_running(false);
            ui.set_uptime_text(SharedString::from("00:00:00"));
            ui.set_active_provider(SharedString::from("—"));
            ui.set_active_relay(SharedString::from("—"));
            ui.set_tunnel_addr(SharedString::from("—"));
            ui.set_active_streams(0);
            ui.set_status_note(SharedString::from("STANDBY · Демон не запущен"));
        }
    }
}

fn main() -> Result<(), slint::PlatformError> {
    let ui = MainWindow::new()?;
    let child_proc: Arc<Mutex<Option<Child>>> = Arc::new(Mutex::new(None));
    let config_loaded = Arc::new(Mutex::new(false));

    {
        let mut loaded = config_loaded.lock().unwrap();
        refresh_ui_state(&ui, &mut loaded);
    }

    // Периодический опрос IPC (каждые 2 секунды)
    let timer = slint::Timer::default();
    {
        let ui_weak = ui.as_weak();
        let loaded_ref = Arc::clone(&config_loaded);
        timer.start(
            slint::TimerMode::Repeated,
            Duration::from_secs(2),
            move || {
                if let Some(ui) = ui_weak.upgrade() {
                    if let Ok(mut loaded) = loaded_ref.lock() {
                        refresh_ui_state(&ui, &mut loaded);
                    }
                }
            },
        );
    }

    // Кнопка "ОБНОВИТЬ"
    {
        let ui_weak = ui.as_weak();
        let loaded_ref = Arc::clone(&config_loaded);
        ui.on_refresh_all(move || {
            if let Some(ui) = ui_weak.upgrade() {
                if let Ok(mut loaded) = loaded_ref.lock() {
                    *loaded = false;
                    refresh_ui_state(&ui, &mut loaded);
                }
            }
        });
    }

    // Кнопка "ЗАПУСТИТЬ ХОСТ" / "ОСТАНОВИТЬ ХОСТ"
    {
        let ui_weak = ui.as_weak();
        let child_ref = Arc::clone(&child_proc);
        ui.on_toggle_host(move || {
            let Some(ui) = ui_weak.upgrade() else { return };
            if ui.get_host_running() {
                if let Ok(mut guard) = child_ref.lock() {
                    if let Some(mut c) = guard.take() {
                        let _ = c.kill();
                        let _ = c.wait();
                    }
                }
                ui.set_host_running(false);
                ui.set_status_note(SharedString::from("STANDBY · Демон остановлен"));
            } else {
                let bin = find_host_binary();
                match Command::new(&bin).arg("-headless").spawn() {
                    Ok(child) => {
                        if let Ok(mut guard) = child_ref.lock() {
                            *guard = Some(child);
                        }
                        ui.set_last_error(SharedString::from(""));
                        ui.set_status_note(SharedString::from("STARTING · Запуск netturn-host..."));
                    }
                    Err(e) => {
                        ui.set_last_error(SharedString::from(format!(
                            "Не удалось запустить {}: {}",
                            bin.display(),
                            e
                        )));
                    }
                }
            }
        });
    }

    // Добавление нового устройства + рендер QR-кода
    {
        let ui_weak = ui.as_weak();
        let loaded_ref = Arc::clone(&config_loaded);
        ui.on_add_device(move |name| {
            let Some(ui) = ui_weak.upgrade() else { return };
            let client = IpcClient::from_user_config();
            let clean = name.trim();
            let dev_name = if clean.is_empty() { "Phone" } else { clean };
            match client.add_device(dev_name) {
                Ok(resp) => {
                    if let Some(qr_img) = render_qr_image(&resp.invite_uri) {
                        ui.set_invite_qr(qr_img);
                        ui.set_has_invite_qr(true);
                    } else {
                        ui.set_has_invite_qr(false);
                    }
                    ui.set_latest_invite_uri(SharedString::from(resp.invite_uri));
                    ui.set_new_device_name(SharedString::from(""));
                    ui.set_copy_feedback(SharedString::from(""));
                    if let Ok(mut loaded) = loaded_ref.lock() {
                        refresh_ui_state(&ui, &mut loaded);
                    }
                }
                Err(e) => {
                    ui.set_last_error(SharedString::from(format!("Ошибка добавления: {}", e)));
                }
            }
        });
    }

    // Отзыв устройства
    {
        let ui_weak = ui.as_weak();
        let loaded_ref = Arc::clone(&config_loaded);
        ui.on_revoke_device(move |device_id| {
            let Some(ui) = ui_weak.upgrade() else { return };
            let client = IpcClient::from_user_config();
            if let Err(e) = client.revoke_device(device_id.as_str()) {
                ui.set_last_error(SharedString::from(format!("Ошибка отзыва: {}", e)));
            } else if let Ok(mut loaded) = loaded_ref.lock() {
                refresh_ui_state(&ui, &mut loaded);
            }
        });
    }

    // Копирование Invite URI в буфер обмена
    {
        let ui_weak = ui.as_weak();
        ui.on_copy_invite_uri(move || {
            let Some(ui) = ui_weak.upgrade() else { return };
            let uri = ui.get_latest_invite_uri().to_string();
            if uri.is_empty() {
                return;
            }
            if let Ok(mut cb) = arboard::Clipboard::new() {
                if cb.set_text(uri).is_ok() {
                    ui.set_copy_feedback(SharedString::from("СКОПИРОВАНО"));
                }
            }
        });
    }

    // Сохранение настроек транспортов (VK Calls + Телемост) и режима выхода
    {
        let ui_weak = ui.as_weak();
        ui.on_save_settings(move || {
            let Some(ui) = ui_weak.upgrade() else { return };
            let client = IpcClient::from_user_config();
            let vk_link = ui.get_cfg_vk_link().trim().to_string();
            let tm_link = ui.get_cfg_telemost_link().trim().to_string();
            let tm_sess = ui.get_cfg_telemost_session().trim().to_string();

            let cfg = HostEditableConfig {
                host_name: ui.get_host_name().to_string(),
                listen_udp: String::new(),
                exit: ExitCfg {
                    mode: if ui.get_cfg_use_upstream() {
                        "upstream".to_string()
                    } else {
                        "direct".to_string()
                    },
                    upstream_addr: ui.get_cfg_upstream_addr().trim().to_string(),
                    upstream_type: "socks5".to_string(),
                },
                providers: vec![
                    ProviderCfg {
                        kind: "vk-calls".to_string(),
                        enabled: !vk_link.is_empty(),
                        priority: 1,
                        links: if vk_link.is_empty() {
                            vec![]
                        } else {
                            vec![vk_link]
                        },
                        session_id: String::new(),
                    },
                    ProviderCfg {
                        kind: "telemost".to_string(),
                        enabled: !tm_link.is_empty(),
                        priority: 2,
                        links: if tm_link.is_empty() {
                            vec![]
                        } else {
                            vec![tm_link]
                        },
                        session_id: tm_sess,
                    },
                ],
            };

            match client.save_config(&cfg) {
                Ok(_) => ui.set_cfg_save_note(SharedString::from("СОХРАНЕНО")),
                Err(e) => ui.set_last_error(SharedString::from(format!("Ошибка сохранения: {}", e))),
            }
        });
    }

    // Проверка доступности транспортов (VK Calls + Яндекс Телемост) в фоновом потоке
    {
        let ui_weak = ui.as_weak();
        ui.on_check_providers(move || {
            let Some(ui) = ui_weak.upgrade() else { return };
            ui.set_checking_providers(true);
            let weak_for_thread = ui.as_weak();
            std::thread::spawn(move || {
                let client = IpcClient::from_user_config();
                let res = client.check_providers();
                let _ = slint::invoke_from_event_loop(move || {
                    if let Some(ui) = weak_for_thread.upgrade() {
                        ui.set_checking_providers(false);
                        match res {
                            Ok(list) => {
                                let items: Vec<ProviderItem> = list
                                    .into_iter()
                                    .map(|p| ProviderItem {
                                        kind: p.provider.into(),
                                        healthy: p.healthy,
                                        relay_addr: p.relay_addr.into(),
                                        latency_ms: (p.latency / 1_000_000) as i32,
                                        error_msg: p.error.into(),
                                    })
                                    .collect();
                                ui.set_providers(ModelRc::new(VecModel::from(items)));
                            }
                            Err(e) => {
                                ui.set_last_error(SharedString::from(format!(
                                    "Ошибка проверки каналов: {}",
                                    e
                                )));
                            }
                        }
                    }
                });
            });
        });
    }

    let _keep_timer = Rc::new(timer);
    let res = ui.run();

    if let Ok(mut guard) = child_proc.lock() {
        if let Some(mut c) = guard.take() {
            let _ = c.kill();
            let _ = c.wait();
        }
    }

    res
}
