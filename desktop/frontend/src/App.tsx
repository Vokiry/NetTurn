import React, { useState, useEffect } from 'react';
import {
  Power,
  Activity,
  Settings,
  Share2,
  ArrowUp,
  ArrowDown,
  Wifi,
  Clock,
  Zap,
  Copy,
  Check,
} from 'lucide-react';
import {
  StartTunnel,
  StopTunnel,
  GetMetrics,
  GetDefaultConfig,
  CheckCallHealth,
} from '../wailsjs/go/main/App';
import { core } from '../wailsjs/go/models';
import './App.css';

type EngineConfig = core.EngineConfig;
type EngineMetrics = core.EngineMetrics;

interface PipelineStep {
  phase: string;
  label: string;
  status: 'PENDING' | 'RUNNING' | 'OK' | 'FAILED';
  message?: string;
}

const DEFAULT_PIPELINE: PipelineStep[] = [
  { phase: 'DNS', label: 'DNS', status: 'PENDING' },
  { phase: 'VK_API', label: 'VK_API', status: 'PENDING' },
  { phase: 'CAPTCHA', label: 'CAPTCHA', status: 'PENDING' },
  { phase: 'WRAP_AEAD', label: 'WRAP', status: 'PENDING' },
  { phase: 'TURN_RELAY', label: 'TURN', status: 'PENDING' },
  { phase: 'WORKERS', label: 'WORKERS', status: 'PENDING' },
  { phase: 'TUN_ADAPTER', label: 'TUN', status: 'PENDING' },
  { phase: 'ACTIVE', label: 'ACTIVE', status: 'PENDING' },
];

const CONNECTING_STATES = new Set([
  'CONNECTING',
  'RESOLVING_DNS',
  'FETCHING_VK_CREDS',
  'SOLVING_CAPTCHA',
  'CONNECTING_TURN',
  'WORKERS_INIT',
  'CONFIGURING_TUN',
  'RECONNECTING',
]);

function hasWailsBackend(): boolean {
  const w = window as any;
  return Boolean(w && w.go && w.go.main && w.go.main.App);
}

function Crosshairs() {
  return (
    <>
      <svg className="vk-cross vk-cross--tl" viewBox="0 0 11 11" aria-hidden="true">
        <path d="M5.5 0v11M0 5.5h11" stroke="currentColor" strokeWidth="1" />
      </svg>
      <svg className="vk-cross vk-cross--tr" viewBox="0 0 11 11" aria-hidden="true">
        <path d="M5.5 0v11M0 5.5h11" stroke="currentColor" strokeWidth="1" />
      </svg>
      <svg className="vk-cross vk-cross--bl" viewBox="0 0 11 11" aria-hidden="true">
        <path d="M5.5 0v11M0 5.5h11" stroke="currentColor" strokeWidth="1" />
      </svg>
      <svg className="vk-cross vk-cross--br" viewBox="0 0 11 11" aria-hidden="true">
        <path d="M5.5 0v11M0 5.5h11" stroke="currentColor" strokeWidth="1" />
      </svg>
    </>
  );
}

export default function App() {
  const [activeTab, setActiveTab] = useState<'dashboard' | 'settings' | 'bridge'>(() => {
    const h = window.location.hash.replace('#', '');
    if (h === 'settings' || h === 'bridge') return h;
    return 'dashboard';
  });
  const [connectionState, setConnectionState] = useState<string>('DISCONNECTED');
  const [tunnelError, setTunnelError] = useState<string>('');
  const [metrics, setMetrics] = useState<EngineMetrics>({
    state: 'DISCONNECTED',
    assigned_ip: '',
    upload_bytes: 0,
    download_bytes: 0,
    upload_rate_bps: 0,
    download_rate_bps: 0,
    active_workers: 0,
    total_workers: 9,
    latency_ms: 0,
    uptime_seconds: 0,
  });

  const [pipeline, setPipeline] = useState<PipelineStep[]>(DEFAULT_PIPELINE);
  const [lastPipelineMessage, setLastPipelineMessage] = useState<string>('');

  const [config, setConfig] = useState<EngineConfig>({
    peer: '',
    password: '',
    device_id: 'linux-desktop',
    vk_links: [''],
    workers: 9,
    obfs: 'audio',
    captcha_mode: 'auto',
    dns: '',
    mtu: 1280,
    tun_name: 'netturn0',
    lan_bridge_enabled: true,
    lan_bridge_port: 24066,
    turn_tcp: false,
    enable_routing: false,
  });

  const [checkResult, setCheckResult] = useState<string>('');
  const [isChecking, setIsChecking] = useState<boolean>(false);
  const [copiedKey, setCopiedKey] = useState<'http' | 'socks5' | null>(null);

  useEffect(() => {
    if (hasWailsBackend()) {
      GetDefaultConfig()
        .then((cfg) => {
          if (cfg) {
            setConfig((prev) => ({
              ...prev,
              ...cfg,
              vk_links: cfg.vk_links && cfg.vk_links.length > 0 ? cfg.vk_links : prev.vk_links,
            }));
          }
        })
        .catch(() => {});
    }

    const rt = (window as any).runtime;
    if (rt && typeof rt.EventsOn === 'function') {
      rt.EventsOn('state_change', (state: string) => {
        setConnectionState(state);
        if (state === 'DISCONNECTED') {
          setPipeline(DEFAULT_PIPELINE);
          setLastPipelineMessage('');
        }
        if (state === 'CONNECTED') {
          setTunnelError('');
        }
      });

      rt.EventsOn('metrics_update', (data: EngineMetrics) => {
        if (data) {
          setMetrics(data);
        }
      });

      rt.EventsOn('pipeline_step', (ev: any) => {
        if (!ev) return;
        setPipeline((prev) =>
          prev.map((step) =>
            step.phase === ev.phase
              ? { ...step, status: ev.status, message: ev.message }
              : step
          )
        );
        if (ev.message) {
          setLastPipelineMessage(`[${ev.phase}] ${ev.message}`);
        }
      });

      rt.EventsOn('tunnel_error', (msg: string) => {
        setConnectionState('ERROR');
        setTunnelError(msg || 'Неизвестная ошибка туннеля');
      });
    }

    const interval = setInterval(() => {
      if (!hasWailsBackend()) return;
      GetMetrics()
        .then((data) => {
          if (data) setMetrics(data);
        })
        .catch(() => {});
    }, 1000);

    return () => {
      clearInterval(interval);
      if (rt && typeof rt.EventsOff === 'function') {
        rt.EventsOff('state_change', 'metrics_update', 'pipeline_step', 'tunnel_error');
      }
    };
  }, []);

  const isConnected = connectionState === 'CONNECTED';
  const isConnecting = CONNECTING_STATES.has(connectionState);
  const isError = connectionState === 'ERROR';
  const isConfigured = Boolean(config.peer.trim() && config.password.trim());

  const handleToggleConnect = async () => {
    if (isConnected || isConnecting) {
      setTunnelError('');
      if (hasWailsBackend()) {
        await StopTunnel();
      }
      setConnectionState('DISCONNECTED');
      setPipeline(DEFAULT_PIPELINE);
      setLastPipelineMessage('');
      return;
    }

    if (!config.peer.trim() || !config.password.trim()) {
      setTunnelError('Укажите адрес VPS и ключ WRAP в разделе «Настройки» перед подключением.');
      setActiveTab('settings');
      return;
    }

    setTunnelError('');
    setPipeline(DEFAULT_PIPELINE);
    setConnectionState('CONNECTING');

    if (!hasWailsBackend()) {
      setConnectionState('ERROR');
      setTunnelError('Wails backend недоступен в режиме предпросмотра.');
      return;
    }

    try {
      await StartTunnel(config);
    } catch (err: any) {
      setConnectionState('ERROR');
      setTunnelError(err?.message || String(err));
    }
  };

  const handleCheckLink = async () => {
    const link = (config.vk_links[0] || '').trim();
    if (!link) return;
    setIsChecking(true);
    setCheckResult('Проверка доступности релея...');
    if (!hasWailsBackend()) {
      setCheckResult('Ошибка проверки: Wails backend недоступен в браузерном предпросмотре.');
      setIsChecking(false);
      return;
    }
    try {
      const res = await CheckCallHealth(link);
      setCheckResult(res);
    } catch (e: any) {
      setCheckResult(`Ошибка проверки: ${e?.message || e}`);
    } finally {
      setIsChecking(false);
    }
  };

  const handleCopyEndpoint = async (key: 'http' | 'socks5', value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopiedKey(key);
      setTimeout(() => {
        setCopiedKey((curr) => (curr === key ? null : curr));
      }, 1800);
    } catch {
      // Clipboard API unavailable in restricted context
    }
  };

  const formatRate = (bps: number) => {
    const bits = bps * 8;
    if (bits >= 1000000) return `${(bits / 1000000).toFixed(1)} Mbps`;
    if (bits >= 1000) return `${(bits / 1000).toFixed(1)} Kbps`;
    return `${bits} bps`;
  };

  const formatBytes = (bytes: number) => {
    if (bytes >= 1073741824) return `${(bytes / 1073741824).toFixed(2)} GB`;
    if (bytes >= 1048576) return `${(bytes / 1048576).toFixed(1)} MB`;
    return `${(bytes / 1024).toFixed(0)} KB`;
  };

  const formatUptime = (seconds: number) => {
    const h = Math.floor(seconds / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    const s = seconds % 60;
    return `${h.toString().padStart(2, '0')}:${m.toString().padStart(2, '0')}:${s.toString().padStart(2, '0')}`;
  };

  const statusLampClass = isConnected
    ? 'vk-lamp--ok'
    : isConnecting
      ? 'vk-lamp--sky'
      : isError
        ? 'vk-lamp--live'
        : '';

  const statusTagClass = isConnected
    ? 'vk-tag--ok'
    : isConnecting
      ? 'vk-tag--sky'
      : isError
        ? 'vk-tag--live'
        : '';

  const statusShortLabel = isConnected
    ? 'ЗАЩИЩЕНО'
    : isConnecting
      ? 'ПОДКЛЮЧЕНИЕ'
      : isError
        ? 'ОШИБКА'
        : 'ОТКЛЮЧЕНО';

  const tabMeta =
    activeTab === 'dashboard'
      ? { idx: '01', title: 'Туннель и телеметрия' }
      : activeTab === 'settings'
        ? { idx: '02', title: 'Параметры сервера' }
        : { idx: '03', title: 'Dual LAN Bridge' };

  const bridgePort = config.lan_bridge_port || 24066;
  const httpBridgeUrl = `http://netturn.local:${bridgePort}`;
  const socksBridgeUrl = `socks5://netturn.local:${bridgePort}`;

  const bridgeStatus = !config.lan_bridge_enabled
    ? { label: 'ОТКЛЮЧЕН', tagClass: '', lampClass: '' }
    : isConnected
      ? { label: 'АКТИВЕН', tagClass: 'vk-tag--ok', lampClass: 'vk-lamp--ok' }
      : { label: 'ОЖИДАНИЕ ТУННЕЛЯ', tagClass: 'vk-tag--sky', lampClass: 'vk-lamp--sky' };

  return (
    <div className="nt-viewport">
      <div className="vk-frame nt-shell">
        <Crosshairs />

        {/* Left Architectural Rail */}
        <aside className="nt-sidebar">
          <div className="nt-brand-cell">
            <div className="vk-art-frame nt-brand-mark">
              <img src="/vokiry-mark.svg" alt="Vokiry //V Orbital" />
            </div>
            <div className="nt-brand-meta">
              <div className="nt-wordmark">NETTURN</div>
              <div className="nt-brand-sub">
                <span>//</span> VK CALLS RELAY
              </div>
            </div>
          </div>

          <div className="nt-nav-cell">
            <div className="vk-label vk-label--bracket nt-nav-heading">НАВИГАЦИЯ</div>
            <nav className="nt-nav-list" aria-label="Разделы NetTurn">
              <button
                type="button"
                className={`nt-nav-item ${activeTab === 'dashboard' ? 'is-active' : ''}`}
                onClick={() => setActiveTab('dashboard')}
              >
                <span className="nt-nav-idx">01</span>
                <span className="nt-nav-icon">
                  <Activity size={15} />
                </span>
                <span>Туннель</span>
              </button>

              <button
                type="button"
                className={`nt-nav-item ${activeTab === 'settings' ? 'is-active' : ''}`}
                onClick={() => setActiveTab('settings')}
              >
                <span className="nt-nav-idx">02</span>
                <span className="nt-nav-icon">
                  <Settings size={15} />
                </span>
                <span>Настройки</span>
              </button>

              <button
                type="button"
                className={`nt-nav-item ${activeTab === 'bridge' ? 'is-active' : ''}`}
                onClick={() => setActiveTab('bridge')}
              >
                <span className="nt-nav-idx">03</span>
                <span className="nt-nav-icon">
                  <Share2 size={15} />
                </span>
                <span>LAN Мост</span>
              </button>
            </nav>
          </div>

          <div className="nt-sidebar-footer">
            <div className="vk-oled nt-status-well">
              <div className="nt-status-row">
                <span className={`vk-lamp ${statusLampClass}`} />
                <span
                  className={`nt-status-label ${
                    isConnected ? 'is-ok' : isConnecting ? 'is-sky' : isError ? 'is-danger' : ''
                  }`}
                >
                  {statusShortLabel}
                </span>
              </div>
              <div className="nt-status-detail">
                {isConnected
                  ? `IP: ${metrics.assigned_ip || '—'}`
                  : isConnecting
                    ? `PHASE: ${connectionState}`
                    : 'Трафик идёт напрямую'}
              </div>
              <div className="nt-sidebar-meta">
                <span>
                  OBFS: <strong>{config.obfs === 'video' ? 'VP8' : 'OPUS'}</strong>
                </span>
                <span>
                  WORKERS: <strong>{config.workers}</strong>
                </span>
              </div>
            </div>
          </div>
        </aside>

        {/* Main Workspace */}
        <main className="nt-main">
          <header className="nt-topbar">
            <div className="nt-topbar-title">
              <span className="nt-topbar-idx">{tabMeta.idx} //</span>
              <span className="nt-topbar-name">{tabMeta.title}</span>
            </div>
            <div className="nt-topbar-right">
              <span className={`vk-tag ${statusTagClass}`}>
                <span className={`vk-lamp ${statusLampClass}`} />
                {connectionState}
              </span>
            </div>
          </header>

          <div className="nt-scroll">
            {activeTab === 'dashboard' && (
              <>
                {/* Main Active Tunnel Module with 1.5px Sky -> Mauve Beam */}
                <section className="vk-frame">
                  <Crosshairs />
                  <div className="vk-cell--hero nt-hero">
                    <div className="nt-hero-top">
                      <div className="nt-hero-copy">
                        <div className="nt-hero-eyebrow">
                          <span className="vk-label vk-label--bracket">ТУННЕЛЬНЫЙ КАНАЛ</span>
                          <span className="vk-tag vk-tag--telemetry">
                            TUN: {config.tun_name || 'netturn0'}
                          </span>
                          <span className="vk-tag vk-tag--soul">
                            {config.obfs === 'video' ? 'VP8 PT 96' : 'OPUS PT 111'}
                          </span>
                        </div>
                        <h1 className="nt-hero-title">
                          {isConnected
                            ? 'Туннель активен'
                            : isConnecting
                              ? 'Установка соединения'
                              : isError
                                ? 'Ошибка подключения'
                                : 'Готов к подключению'}
                        </h1>
                        <p className="nt-hero-desc">
                          {isConnected
                            ? 'Пакеты шифруются ChaCha20-Poly1305 WRAP и маскируются под медиа-трафик VK Calls через релеи OKCDN.'
                            : isConnecting
                              ? 'Выполняется последовательный запуск фаз конвейера TURN и настройка виртуального адаптера.'
                              : isConfigured
                                ? `Сервер ${config.peer} настроен. Нажмите кнопку справа для запуска каскада воркеров OKCDN.`
                                : 'Задайте адрес VPS сервера, ключ WRAP и ссылку звонка VK Calls в разделе «Настройки».'}
                        </p>
                      </div>

                      <div className="nt-hero-actions">
                        <button
                          type="button"
                          className={`vk-btn nt-cta ${
                            isConnected || isConnecting ? 'vk-btn--danger' : 'vk-btn--ink'
                          }`}
                          onClick={handleToggleConnect}
                        >
                          <Power size={16} />
                          {isConnected
                            ? 'Отключить'
                            : isConnecting
                              ? 'Прервать'
                              : 'Подключить'}
                        </button>
                        {!isConfigured && !isConnected && !isConnecting && (
                          <button
                            type="button"
                            className="vk-btn vk-btn--ghost vk-btn--sm"
                            onClick={() => setActiveTab('settings')}
                          >
                            Открыть настройки
                          </button>
                        )}
                      </div>
                    </div>

                    {/* Recessed OLED Connection Pipeline */}
                    <div className="vk-oled nt-pipeline-well">
                      <div className="nt-pipeline-header">
                        <span className="vk-label vk-label--bracket">
                          КОНВЕЙЕР ПОДКЛЮЧЕНИЯ // 8 ФАЗ
                        </span>
                        <span className="vk-mono" style={{ fontSize: '11px', color: 'var(--vk-text-dim)' }}>
                          {pipeline.filter((s) => s.status === 'OK').length} / {pipeline.length} OK
                        </span>
                      </div>

                      <div className="nt-pipeline-grid">
                        {pipeline.map((step, idx) => {
                          const stepClass =
                            step.status === 'OK'
                              ? 'is-ok'
                              : step.status === 'RUNNING'
                                ? 'is-running'
                                : step.status === 'FAILED'
                                  ? 'is-failed'
                                  : '';
                          const lampClass =
                            step.status === 'OK'
                              ? 'vk-lamp--ok'
                              : step.status === 'RUNNING'
                                ? 'vk-lamp--sky'
                                : step.status === 'FAILED'
                                  ? 'vk-lamp--live'
                                  : '';

                          return (
                            <div
                              key={step.phase}
                              className={`nt-step-cell ${stepClass}`}
                              title={step.message || `${step.phase}: ${step.status}`}
                            >
                              <div className="nt-step-head">
                                <span className="nt-step-num">
                                  {String(idx + 1).padStart(2, '0')}
                                </span>
                                <span className={`vk-lamp ${lampClass}`} />
                              </div>
                              <span className="nt-step-name">{step.label}</span>
                            </div>
                          );
                        })}
                      </div>

                      <div className="nt-pipeline-log">
                        <span
                          className={`nt-pipeline-log-msg ${
                            tunnelError
                              ? 'is-error'
                              : lastPipelineMessage
                                ? 'is-active'
                                : ''
                          }`}
                        >
                          <span>&gt;</span>
                          <span>
                            {tunnelError ||
                              lastPipelineMessage ||
                              (isConnected
                                ? 'Туннель работает в штатном режиме.'
                                : 'Ожидание команды запуска туннеля.')}
                          </span>
                        </span>
                        <span className="vk-mono" style={{ color: 'var(--vk-text-faint)' }}>
                          MTU {config.mtu}
                        </span>
                      </div>
                    </div>
                  </div>
                </section>

                {/* Live Telemetry 4-Column 1px Matrix */}
                <section className="vk-frame">
                  <Crosshairs />
                  <div className="vk-matrix nt-metrics-matrix">
                    <div className="vk-cell nt-metric-cell">
                      <div className="nt-metric-head">
                        <span className="vk-label">ВХОДЯЩАЯ</span>
                        <span className="nt-metric-icon is-telemetry">
                          <ArrowDown size={14} />
                        </span>
                      </div>
                      <div className="vk-oled nt-metric-oled">
                        <span
                          className={`nt-metric-val ${
                            metrics.download_rate_bps > 0 ? 'is-telemetry' : ''
                          }`}
                        >
                          {formatRate(metrics.download_rate_bps)}
                        </span>
                      </div>
                      <div className="nt-metric-sub">
                        ВСЕГО: {formatBytes(metrics.download_bytes)}
                      </div>
                    </div>

                    <div className="vk-cell nt-metric-cell">
                      <div className="nt-metric-head">
                        <span className="vk-label">ИСХОДЯЩАЯ</span>
                        <span className="nt-metric-icon is-sky">
                          <ArrowUp size={14} />
                        </span>
                      </div>
                      <div className="vk-oled nt-metric-oled">
                        <span
                          className={`nt-metric-val ${
                            metrics.upload_rate_bps > 0 ? 'is-sky' : ''
                          }`}
                        >
                          {formatRate(metrics.upload_rate_bps)}
                        </span>
                      </div>
                      <div className="nt-metric-sub">
                        ВСЕГО: {formatBytes(metrics.upload_bytes)}
                      </div>
                    </div>

                    <div className="vk-cell nt-metric-cell">
                      <div className="nt-metric-head">
                        <span className="vk-label">ВОРКЕРЫ</span>
                        <span className="nt-metric-icon is-sky">
                          <Wifi size={14} />
                        </span>
                      </div>
                      <div className="vk-oled nt-metric-oled">
                        <span className="nt-metric-val">
                          {metrics.active_workers} / {metrics.total_workers || config.workers}
                        </span>
                      </div>
                      <div className="nt-metric-sub">ПОТОКИ OKCDN TURN</div>
                    </div>

                    <div className="vk-cell nt-metric-cell">
                      <div className="nt-metric-head">
                        <span className="vk-label">СЕССИЯ</span>
                        <span className="nt-metric-icon is-soul">
                          <Clock size={14} />
                        </span>
                      </div>
                      <div className="vk-oled nt-metric-oled">
                        <span className="nt-metric-val">
                          {formatUptime(metrics.uptime_seconds)}
                        </span>
                      </div>
                      <div className="nt-metric-sub">
                        {isConnected
                          ? metrics.latency_ms > 0
                            ? `RTT: ${metrics.latency_ms} MS`
                            : 'КАНАЛ АКТИВЕН'
                          : 'STANDBY'}
                      </div>
                    </div>
                  </div>
                </section>

                {/* Compact Spec Summary Matrix (100% Real Config & Live State) */}
                <section className="vk-frame">
                  <Crosshairs />
                  <div className="vk-matrix nt-summary-matrix">
                    <div className="vk-cell nt-summary-cell">
                      <span className="vk-label vk-label--bracket">КОНФИГУРАЦИЯ УЗЛА</span>
                      <div>
                        <div className="vk-spec-row">
                          <span className="vk-spec-row__k">VPS PEER</span>
                          <span className="vk-spec-row__v">
                            {config.peer.trim() || 'НЕ ЗАДАН'}
                          </span>
                        </div>
                        <div className="vk-spec-row">
                          <span className="vk-spec-row__k">МАРШРУТИЗАЦИЯ</span>
                          <span className="vk-spec-row__v">
                            {config.enable_routing ? '0.0.0.0/1 (FULL VPN)' : 'SPLIT / PROXY ONLY'}
                          </span>
                        </div>
                      </div>
                    </div>

                    <div className="vk-cell nt-summary-cell">
                      <span className="vk-label vk-label--bracket">ЛОКАЛЬНЫЙ МОСТ</span>
                      <div>
                        <div className="vk-spec-row">
                          <span className="vk-spec-row__k">LAN BRIDGE</span>
                          <span className="vk-spec-row__v">{bridgeStatus.label}</span>
                        </div>
                        <div className="vk-spec-row">
                          <span className="vk-spec-row__k">SOCKS5 / HTTP</span>
                          <span className="vk-spec-row__v">
                            {config.lan_bridge_enabled ? `PORT ${bridgePort}` : 'ВЫКЛЮЧЕН'}
                          </span>
                        </div>
                      </div>
                    </div>
                  </div>
                </section>
              </>
            )}

            {activeTab === 'settings' && (
              <section className="vk-frame">
                <Crosshairs />
                <div className="vk-matrix nt-form-matrix">
                  <div className="vk-cell--hero nt-section-header">
                    <div>
                      <span className="vk-label vk-label--bracket">02 // ПАРАМЕТРЫ СЕРВЕРА</span>
                      <h2 className="nt-section-title">Подключение и транспорт</h2>
                      <p className="nt-section-desc">
                        Параметры применяются при следующем запуске туннеля через Go Engine.
                      </p>
                    </div>
                  </div>

                  {tunnelError && (
                    <div className="vk-cell nt-field-cell">
                      <div className="vk-oled nt-check-well is-error">
                        <span className="vk-lamp vk-lamp--live" />
                        <span>{tunnelError}</span>
                      </div>
                    </div>
                  )}

                  <div className="nt-form-row-2">
                    <div className="vk-cell nt-field-cell">
                      <label className="nt-field-label" htmlFor="nt-peer">
                        <span>Адрес VPS сервера (IP:Port)</span>
                        <span className="nt-field-code">PEER</span>
                      </label>
                      <input
                        id="nt-peer"
                        className="vk-input nt-input-mono"
                        value={config.peer}
                        onChange={(e) => setConfig({ ...config, peer: e.target.value })}
                        placeholder="198.51.100.1:56003"
                        autoComplete="off"
                      />
                    </div>

                    <div className="vk-cell nt-field-cell">
                      <label className="nt-field-label" htmlFor="nt-password">
                        <span>Пароль авторизации / Ключ WRAP</span>
                        <span className="nt-field-code">AEAD KEY</span>
                      </label>
                      <input
                        id="nt-password"
                        type="password"
                        className="vk-input nt-input-mono"
                        value={config.password}
                        onChange={(e) => setConfig({ ...config, password: e.target.value })}
                        placeholder="Введите секретный ключ WRAP"
                        autoComplete="off"
                      />
                    </div>
                  </div>

                  <div className="vk-cell nt-field-cell">
                    <label className="nt-field-label" htmlFor="nt-vk-link">
                      <span>Ссылка на звонок VK Calls</span>
                      <span className="nt-field-code">TURN RELAY</span>
                    </label>
                    <div className="nt-inline-row">
                      <input
                        id="nt-vk-link"
                        className="vk-input nt-input-mono"
                        value={config.vk_links[0] || ''}
                        onChange={(e) => setConfig({ ...config, vk_links: [e.target.value] })}
                        placeholder="https://vk.com/call/join/..."
                        autoComplete="off"
                      />
                      <button
                        type="button"
                        className="vk-btn vk-btn--signal"
                        onClick={handleCheckLink}
                        disabled={isChecking || !(config.vk_links[0] || '').trim()}
                      >
                        <Zap size={14} />
                        {isChecking ? 'Проверка...' : 'Проверить'}
                      </button>
                    </div>
                    {checkResult && (
                      <div
                        className={`vk-oled nt-check-well ${
                          checkResult.includes('Ошибка') ? 'is-error' : 'is-ok'
                        }`}
                      >
                        <span
                          className={`vk-lamp ${
                            checkResult.includes('Ошибка') ? 'vk-lamp--live' : 'vk-lamp--ok'
                          }`}
                        />
                        <span>{checkResult}</span>
                      </div>
                    )}
                  </div>

                  <div className="nt-form-row-2">
                    <div className="vk-cell nt-field-cell">
                      <label className="nt-field-label" htmlFor="nt-workers">
                        <span>Количество воркеров (потоков)</span>
                        <span className="nt-field-code">POOL</span>
                      </label>
                      <select
                        id="nt-workers"
                        className="vk-select"
                        value={config.workers}
                        onChange={(e) =>
                          setConfig({ ...config, workers: parseInt(e.target.value, 10) })
                        }
                      >
                        <option value={9}>9 воркеров (Рекомендуется)</option>
                        <option value={18}>18 воркеров (Высокая скорость)</option>
                        <option value={27}>27 воркеров (Экстремальный)</option>
                      </select>
                    </div>

                    <div className="vk-cell nt-field-cell">
                      <label className="nt-field-label" htmlFor="nt-obfs">
                        <span>Режим обфускации RTP</span>
                        <span className="nt-field-code">PAYLOAD</span>
                      </label>
                      <select
                        id="nt-obfs"
                        className="vk-select"
                        value={config.obfs}
                        onChange={(e) => setConfig({ ...config, obfs: e.target.value })}
                      >
                        <option value="audio">Opus Audio (PT 111)</option>
                        <option value="video">VP8 Video (PT 96)</option>
                      </select>
                    </div>
                  </div>

                  <div className="vk-cell nt-field-cell">
                    <label className="nt-toggle-label">
                      <input
                        type="checkbox"
                        className="nt-checkbox"
                        checked={config.enable_routing}
                        onChange={(e) =>
                          setConfig({ ...config, enable_routing: e.target.checked })
                        }
                      />
                      <div>
                        <div className="nt-toggle-title">
                          Перехватывать весь интернет (VPN маршруты 0.0.0.0/1)
                        </div>
                        <div className="nt-toggle-desc">
                          Оставьте выключенным, если уже подключены к другому VPN — трафик можно
                          направлять через SOCKS5 / HTTP мост на порту {bridgePort}.
                        </div>
                      </div>
                    </label>
                  </div>
                </div>
              </section>
            )}

            {activeTab === 'bridge' && (
              <section className="vk-frame">
                <Crosshairs />
                <div className="vk-matrix nt-form-matrix">
                  <div className="vk-cell--hero nt-section-header">
                    <div>
                      <span className="vk-label vk-label--bracket">
                        03 // DUAL LAN BRIDGE · PCVPN
                      </span>
                      <h2 className="nt-section-title">Локальный прокси-мост</h2>
                      <p className="nt-section-desc">
                        Раздача туннелированного соединения на смартфоны, Smart TV и консоли в
                        домашней сети через единый порт с автоопределением SOCKS5 и HTTP CONNECT.
                      </p>
                    </div>
                    <span className={`vk-tag ${bridgeStatus.tagClass}`}>
                      <span className={`vk-lamp ${bridgeStatus.lampClass}`} />
                      {bridgeStatus.label}
                    </span>
                  </div>

                  <div className="nt-form-row-2">
                    <div className="vk-cell nt-field-cell">
                      <label className="nt-toggle-label">
                        <input
                          type="checkbox"
                          className="nt-checkbox"
                          checked={config.lan_bridge_enabled}
                          onChange={(e) =>
                            setConfig({ ...config, lan_bridge_enabled: e.target.checked })
                          }
                        />
                        <div>
                          <div className="nt-toggle-title">
                            Включить автоопределение SOCKS5 + HTTP CONNECT
                          </div>
                          <div className="nt-toggle-desc">
                            Запускается автоматически вместе с активным туннелем NetTurn.
                          </div>
                        </div>
                      </label>
                    </div>

                    <div className="vk-cell nt-field-cell">
                      <label className="nt-field-label" htmlFor="nt-bridge-port">
                        <span>Порт прослушивания</span>
                        <span className="nt-field-code">TCP PORT</span>
                      </label>
                      <input
                        id="nt-bridge-port"
                        type="number"
                        min={1024}
                        max={65535}
                        className="vk-input nt-input-mono"
                        value={config.lan_bridge_port}
                        onChange={(e) => {
                          const parsed = parseInt(e.target.value, 10);
                          setConfig({
                            ...config,
                            lan_bridge_port: Number.isNaN(parsed) ? 24066 : parsed,
                          });
                        }}
                      />
                    </div>
                  </div>

                  <div className="nt-form-row-2">
                    <div className="vk-cell nt-endpoint-cell">
                      <div className="nt-endpoint-head">
                        <span className="vk-label vk-label--bracket">HTTP CONNECT PROXY</span>
                        <button
                          type="button"
                          className="vk-btn vk-btn--ghost vk-btn--sm"
                          onClick={() => handleCopyEndpoint('http', httpBridgeUrl)}
                          disabled={!config.lan_bridge_enabled}
                        >
                          {copiedKey === 'http' ? <Check size={12} /> : <Copy size={12} />}
                          {copiedKey === 'http' ? 'Скопировано' : 'Копировать'}
                        </button>
                      </div>
                      <div className="vk-oled nt-endpoint-well">
                        <span
                          className={`nt-endpoint-url ${
                            !config.lan_bridge_enabled ? 'is-muted' : ''
                          }`}
                        >
                          {httpBridgeUrl}
                        </span>
                      </div>
                    </div>

                    <div className="vk-cell nt-endpoint-cell">
                      <div className="nt-endpoint-head">
                        <span className="vk-label vk-label--bracket">SOCKS5 PROXY</span>
                        <button
                          type="button"
                          className="vk-btn vk-btn--ghost vk-btn--sm"
                          onClick={() => handleCopyEndpoint('socks5', socksBridgeUrl)}
                          disabled={!config.lan_bridge_enabled}
                        >
                          {copiedKey === 'socks5' ? <Check size={12} /> : <Copy size={12} />}
                          {copiedKey === 'socks5' ? 'Скопировано' : 'Копировать'}
                        </button>
                      </div>
                      <div className="vk-oled nt-endpoint-well">
                        <span
                          className={`nt-endpoint-url ${
                            !config.lan_bridge_enabled ? 'is-muted' : ''
                          }`}
                        >
                          {socksBridgeUrl}
                        </span>
                      </div>
                    </div>
                  </div>

                  <div className="vk-cell nt-summary-cell">
                    <span className="vk-label vk-label--bracket">СПЕЦИФИКАЦИЯ МОСТА</span>
                    <div>
                      <div className="vk-spec-row">
                        <span className="vk-spec-row__k">ПРОТОКОЛЫ</span>
                        <span className="vk-spec-row__v">SOCKS5 + HTTP CONNECT (AUTO-DETECT)</span>
                      </div>
                      <div className="vk-spec-row">
                        <span className="vk-spec-row__k">ИНТЕРФЕЙС TUN</span>
                        <span className="vk-spec-row__v">{config.tun_name || 'netturn0'}</span>
                      </div>
                      <div className="vk-spec-row">
                        <span className="vk-spec-row__k">MTU АДАПТЕРА</span>
                        <span className="vk-spec-row__v">{config.mtu} BYTES</span>
                      </div>
                    </div>
                  </div>
                </div>
              </section>
            )}
          </div>
        </main>
      </div>
    </div>
  );
}
