use serde::Deserialize;
use std::fs;
use std::path::PathBuf;
use std::time::Duration;

#[derive(Debug, Clone, Deserialize)]
pub struct HostFileConfig {
    #[serde(default)]
    pub ipc_addr: String,
    #[serde(default)]
    pub ipc_token: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct HostStatus {
    pub running: bool,
    pub host_name: String,
    pub exit_mode: String,
    #[serde(default)]
    pub active_provider: String,
    #[serde(default)]
    pub active_relay: String,
    #[serde(default)]
    pub tunnel_addr: String,
    pub device_count: i32,
    #[serde(default)]
    pub active_streams: i64,
    #[serde(default)]
    pub bytes_in: i64,
    #[serde(default)]
    pub bytes_out: i64,
    pub uptime_seconds: i64,
    pub ipc_addr: String,
    #[serde(default)]
    pub last_error: String,
}

#[derive(Debug, Clone, serde::Serialize, Deserialize)]
pub struct ExitCfg {
    pub mode: String,
    #[serde(default)]
    pub upstream_addr: String,
    #[serde(default)]
    pub upstream_type: String,
}

#[derive(Debug, Clone, serde::Serialize, Deserialize)]
pub struct ProviderCfg {
    pub kind: String,
    pub enabled: bool,
    pub priority: i32,
    #[serde(default)]
    pub links: Vec<String>,
    #[serde(default)]
    pub session_id: String,
}

#[derive(Debug, Clone, serde::Serialize, Deserialize)]
pub struct HostEditableConfig {
    pub host_name: String,
    #[serde(default)]
    pub listen_udp: String,
    pub exit: ExitCfg,
    #[serde(default)]
    pub providers: Vec<ProviderCfg>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct PublicDevice {
    pub id: String,
    pub name: String,
    pub key_id: String,
    pub created_at: String,
    pub revoked: bool,
}

#[derive(Debug, Deserialize)]
struct DevicesResp {
    devices: Vec<PublicDevice>,
}

#[derive(Debug, Deserialize)]
pub struct AddDeviceResp {
    pub invite_uri: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ProviderHealth {
    pub provider: String,
    pub healthy: bool,
    #[serde(default)]
    pub relay_addr: String,
    pub latency: i64, // Go time.Duration in nanoseconds
    #[serde(default)]
    pub error: String,
}

#[derive(Debug, Deserialize)]
struct ProviderHealthResp {
    providers: Vec<ProviderHealth>,
}

pub struct IpcClient {
    base_url: String,
    token: String,
    agent: ureq::Agent,
}

impl IpcClient {
    pub fn from_user_config() -> Self {
        let mut addr = "127.0.0.1:24067".to_string();
        let mut token = String::new();

        if let Some(cfg_path) = host_config_path() {
            if let Ok(raw) = fs::read_to_string(cfg_path) {
                if let Ok(parsed) = serde_json::from_str::<HostFileConfig>(&raw) {
                    if !parsed.ipc_addr.is_empty() {
                        addr = parsed.ipc_addr;
                    }
                    token = parsed.ipc_token;
                }
            }
        }

        let agent = ureq::AgentBuilder::new()
            .timeout_connect(Duration::from_secs(2))
            .timeout(Duration::from_secs(8))
            .build();

        Self {
            base_url: format!("http://{}", addr),
            token,
            agent,
        }
    }

    pub fn addr(&self) -> &str {
        self.base_url.trim_start_matches("http://")
    }

    fn auth(&self, req: ureq::Request) -> ureq::Request {
        if self.token.is_empty() {
            req
        } else {
            req.set("Authorization", &format!("Bearer {}", self.token))
        }
    }

    pub fn get_status(&self) -> Result<HostStatus, String> {
        let resp = self
            .auth(self.agent.get(&format!("{}/api/v1/status", self.base_url)))
            .call()
            .map_err(|e| e.to_string())?;
        resp.into_json::<HostStatus>().map_err(|e| e.to_string())
    }

    pub fn list_devices(&self) -> Result<Vec<PublicDevice>, String> {
        let resp = self
            .auth(self.agent.get(&format!("{}/api/v1/devices", self.base_url)))
            .call()
            .map_err(|e| e.to_string())?;
        let parsed: DevicesResp = resp.into_json().map_err(|e| e.to_string())?;
        Ok(parsed.devices)
    }

    pub fn add_device(&self, name: &str) -> Result<AddDeviceResp, String> {
        let resp = self
            .auth(self.agent.post(&format!("{}/api/v1/devices", self.base_url)))
            .send_json(ureq::json!({ "name": name }))
            .map_err(|e| e.to_string())?;
        resp.into_json::<AddDeviceResp>().map_err(|e| e.to_string())
    }

    pub fn revoke_device(&self, device_id: &str) -> Result<(), String> {
        self.auth(
            self.agent
                .post(&format!("{}/api/v1/devices/revoke", self.base_url)),
        )
        .send_json(ureq::json!({ "device_id": device_id }))
        .map_err(|e| e.to_string())?;
        Ok(())
    }

    pub fn check_providers(&self) -> Result<Vec<ProviderHealth>, String> {
        let resp = self
            .auth(
                self.agent
                    .get(&format!("{}/api/v1/providers/health", self.base_url)),
            )
            .call()
            .map_err(|e| e.to_string())?;
        let parsed: ProviderHealthResp = resp.into_json().map_err(|e| e.to_string())?;
        Ok(parsed.providers)
    }

    pub fn get_config(&self) -> Result<HostEditableConfig, String> {
        let resp = self
            .auth(self.agent.get(&format!("{}/api/v1/config", self.base_url)))
            .call()
            .map_err(|e| e.to_string())?;
        resp.into_json::<HostEditableConfig>()
            .map_err(|e| e.to_string())
    }

    pub fn save_config(&self, cfg: &HostEditableConfig) -> Result<(), String> {
        self.auth(self.agent.post(&format!("{}/api/v1/config", self.base_url)))
            .send_json(cfg)
            .map_err(|e| e.to_string())?;
        Ok(())
    }
}

pub fn host_config_path() -> Option<PathBuf> {
    dirs::config_dir().map(|d| d.join("NetTurn").join("host.json"))
}
