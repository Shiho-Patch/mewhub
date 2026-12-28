import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:provider/provider.dart';

import '../../core/i18n.dart';
import '../../data/proxy_config.dart';
import '../../data/settings.dart';
import '../../state/settings_store.dart';
import '../../work/work.dart';
import '../settings/qr_pages.dart';
import '../theme.dart';
import '../widgets/common.dart';
import '../widgets/motion.dart';
import '../widgets/provider_logo.dart';
import 'work_install_guide_card.dart';
import 'work_node_detail_page.dart';
import 'work_ssh_deploy_sheet.dart';

bool get _supportsQrScanner =>
    !kIsWeb &&
    (defaultTargetPlatform == TargetPlatform.android ||
        defaultTargetPlatform == TargetPlatform.iOS ||
        defaultTargetPlatform == TargetPlatform.macOS);

IconData _agentIcon(WorkDeployAgent agent) => workDeployAgentIcon(agent);

/// Parsed host/address, port, and TLS scheme extracted from user input such as
/// `work.example.com:8443`, `1.2.3.4:8445`, `https://work.example.com`, or
/// `[2001:db8::1]:8443`.
({String address, int port, bool useTls}) parseWorkNodeEndpoint(
  String raw, {
  bool defaultTls = true,
  int defaultPort = 8443,
}) {
  final trimmed = raw.trim().replaceAll(RegExp(r'/+$'), '');
  if (trimmed.isEmpty) {
    return (address: '', port: defaultPort, useTls: defaultTls);
  }

  if (trimmed.startsWith('http://') || trimmed.startsWith('https://')) {
    final uri = Uri.tryParse(trimmed);
    if (uri != null && uri.host.isNotEmpty) {
      final useTls = uri.scheme == 'https';
      final port = uri.hasPort ? uri.port : (useTls ? 443 : 80);
      final hasPath = uri.path.isNotEmpty && uri.path != '/';
      return (address: hasPath ? trimmed : uri.host, port: port, useTls: useTls);
    }
  }

  // Bracketed IPv6: [2001:db8::1]:8443 or [2001:db8::1]
  if (trimmed.startsWith('[')) {
    final closeIdx = trimmed.indexOf(']');
    if (closeIdx > 1) {
      final host = trimmed.substring(1, closeIdx);
      final rest = trimmed.substring(closeIdx + 1);
      if (rest.startsWith(':')) {
        final parsedPort = int.tryParse(rest.substring(1));
        if (parsedPort != null && parsedPort >= 1 && parsedPort <= 65535) {
          return (address: host, port: parsedPort, useTls: defaultTls);
        }
      }
      return (address: host, port: defaultPort, useTls: defaultTls);
    }
  }

  // Host:port with a single colon (IPv4 or domain name)
  final firstColon = trimmed.indexOf(':');
  final lastColon = trimmed.lastIndexOf(':');
  if (firstColon > 0 && firstColon == lastColon) {
    final host = trimmed.substring(0, firstColon).trim();
    final portText = trimmed.substring(firstColon + 1).trim();
    final parsedPort = int.tryParse(portText);
    if (host.isNotEmpty && parsedPort != null && parsedPort >= 1 && parsedPort <= 65535) {
      return (address: host, port: parsedPort, useTls: defaultTls);
    }
  }

  // Bare host or unbracketed IPv6
  return (address: trimmed, port: defaultPort, useTls: defaultTls);
}

/// Applies or replaces [port] on [raw] server endpoint input while preserving
/// URL scheme, path/query, and IPv6 brackets cleanly.
String applyWorkNodePort(String raw, int port) {
  final trimmed = raw.trim();
  if (trimmed.isEmpty) return '';

  if (trimmed.startsWith('http://') || trimmed.startsWith('https://')) {
    final uri = Uri.tryParse(trimmed);
    if (uri != null && uri.host.isNotEmpty) {
      return uri.replace(port: port).toString();
    }
  }

  // Preserve optional path/query/fragment after the authority part.
  final slashIdx = trimmed.indexOf('/');
  final authority = slashIdx >= 0 ? trimmed.substring(0, slashIdx) : trimmed;
  final suffix = slashIdx >= 0 ? trimmed.substring(slashIdx) : '';

  if (authority.isEmpty) return trimmed;

  // Bracketed IPv6: [2001:db8::1] or [2001:db8::1]:8443
  if (authority.startsWith('[')) {
    final closeIdx = authority.indexOf(']');
    if (closeIdx > 1) {
      final bracketedHost = authority.substring(0, closeIdx + 1);
      return '$bracketedHost:$port$suffix';
    }
    return trimmed;
  }

  final firstColon = authority.indexOf(':');
  final lastColon = authority.lastIndexOf(':');
  // Unbracketed IPv6 (multiple colons)
  if (firstColon >= 0 && firstColon != lastColon) {
    return '[$authority]:$port$suffix';
  }
  // Host:port (single colon)
  if (firstColon > 0 && firstColon == lastColon) {
    final host = authority.substring(0, firstColon).trim();
    if (host.isEmpty) return trimmed;
    return '$host:$port$suffix';
  }
  // Bare IPv4 or hostname
  return '$authority:$port$suffix';
}

/// Lists configured remote MewHub Work nodes with live status, agent identity
/// (Codex CLI / Claude Code / OpenCode), endpoint separation, latency, security tier,
/// WorkPack update indicators, and entry points to deployment and pairing.
class WorkNodesPage extends StatelessWidget {
  const WorkNodesPage({super.key});

  void _openDeployCenter(BuildContext context) {
    Navigator.of(context).pushNamed('/work/deploy');
  }

  void _openConnectPage(BuildContext context) {
    Navigator.of(context).push(MewPageRoute<void>(builder: (_) => const WorkNodeConnectPage()));
  }

  void _openDetailPage(BuildContext context, String nodeId) {
    Navigator.of(context).push(MewPageRoute<void>(builder: (_) => WorkNodeDetailPage(nodeId: nodeId)));
  }

  @override
  Widget build(BuildContext context) {
    final work = maybeWatchWorkState(context);
    final settings = context.watch<SettingsStore>().value;
    final nodes = work?.nodes ?? const <WorkNode>[];
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.of(context);
    final dark = theme.brightness == Brightness.dark;
    final onlineCount = nodes.where((node) {
      final state = work?.connectionStateFor(node.id);
      return state == WorkConnectionState.connected || state == WorkConnectionState.degradedSse || node.online;
    }).length;

    return Scaffold(
      appBar: AppBar(
        title: Text(t('云电脑节点', 'Cloud Server Nodes')),
        actions: [
          IconButton(
            key: const ValueKey('work-nodes-tutorial-btn'),
            tooltip: t('查看部署教程', 'Deployment guide'),
            icon: const Icon(Icons.menu_book_outlined),
            onPressed: () =>
                openWorkExternalUrl(context, tutorialUrl, errorLabel: t('无法打开部署教程', 'Could not open deployment guide')),
          ),
          PopupMenuButton<String>(
            key: const ValueKey('work-nodes-add-btn'),
            tooltip: t('添加节点', 'Add node'),
            icon: const Icon(Icons.add_rounded),
            onSelected: (value) {
              if (value == 'deploy') {
                _openDeployCenter(context);
              } else {
                _openConnectPage(context);
              }
            },
            itemBuilder: (_) => [
              PopupMenuItem(
                value: 'deploy',
                child: ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: Icon(Icons.rocket_launch_outlined, size: 20, color: scheme.primary),
                  title: Text(t('部署新服务器', 'Deploy new server')),
                ),
              ),
              PopupMenuItem(
                value: 'connect',
                child: ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: Icon(Icons.qr_code_scanner_rounded, size: 20, color: scheme.onSurface),
                  title: Text(t('连接已有节点', 'Connect existing node')),
                ),
              ),
            ],
          ),
        ],
      ),
      body: nodes.isEmpty
          ? ListView(
              padding: const EdgeInsets.fromLTRB(16, 10, 16, 40),
              children: [
                EntranceFx(
                  index: 0,
                  child: Container(
                    padding: const EdgeInsets.all(20),
                    decoration: BoxDecoration(
                      gradient: LinearGradient(
                        begin: Alignment.topLeft,
                        end: Alignment.bottomRight,
                        colors: [
                          scheme.primaryContainer.withValues(alpha: dark ? 0.42 : 0.62),
                          mew.cardSurface,
                        ],
                      ),
                      borderRadius: MewRadius.rLg,
                      border: Border.all(color: scheme.primary.withValues(alpha: dark ? 0.30 : 0.22)),
                    ),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Row(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            IconBadge(Icons.dns_outlined, color: scheme.primary, size: 44, iconSize: 22),
                            const SizedBox(width: 12),
                            Expanded(
                              child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: [
                                  Text(
                                    t('连接你的第一台云电脑服务器', 'Connect your first cloud server'),
                                    style: theme.textTheme.titleMedium?.copyWith(fontWeight: FontWeight.w700),
                                  ),
                                  const SizedBox(height: 4),
                                  Text(
                                    t(
                                      '通过 SSH 自动部署或手动脚本启动服务端，端到端加密驱动远端 Codex CLI、Claude Code 与 OpenCode。',
                                      'Deploy via SSH or shell script and drive remote Codex CLI, Claude Code & OpenCode over E2EE.',
                                    ),
                                    style: theme.textTheme.bodySmall?.copyWith(
                                      color: scheme.onSurfaceVariant,
                                      height: 1.4,
                                    ),
                                  ),
                                ],
                              ),
                            ),
                          ],
                        ),
                        const SizedBox(height: 14),
                        Wrap(
                          spacing: 8,
                          runSpacing: 6,
                          children: const [
                            _AgentPillBadge(agent: WorkDeployAgent.codex, showPort: true),
                            _AgentPillBadge(agent: WorkDeployAgent.claude, showPort: true),
                            _AgentPillBadge(agent: WorkDeployAgent.opencode, showPort: true),
                          ],
                        ),
                        const SizedBox(height: 18),
                        SizedBox(
                          width: double.infinity,
                          child: FilledButton.icon(
                            key: const ValueKey('work-nodes-ssh-deploy-btn'),
                            style: FilledButton.styleFrom(
                              padding: const EdgeInsets.symmetric(vertical: 13, horizontal: 16),
                            ),
                            onPressed: () => _openDeployCenter(context),
                            icon: const Icon(Icons.rocket_launch_rounded, size: 18),
                            label: Text(
                              t('部署新服务器（SSH / 手动）', 'Deploy New Server (SSH / Script)'),
                              textAlign: TextAlign.center,
                            ),
                          ),
                        ),
                        const SizedBox(height: 8),
                        SizedBox(
                          width: double.infinity,
                          child: OutlinedButton.icon(
                            key: const ValueKey('work-nodes-empty-add-btn'),
                            style: OutlinedButton.styleFrom(
                              padding: const EdgeInsets.symmetric(vertical: 13, horizontal: 16),
                            ),
                            onPressed: () => _openConnectPage(context),
                            icon: const Icon(Icons.qr_code_scanner_rounded, size: 18),
                            label: Text(
                              t('连接已有节点（扫码 / 密钥）', 'Connect Existing Node (QR / Secret)'),
                              textAlign: TextAlign.center,
                            ),
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
                const SizedBox(height: 12),
                EntranceFx(
                  index: 1,
                  child: MewCard(
                    padding: const EdgeInsets.all(14),
                    borderRadius: MewRadius.rLg,
                    color: scheme.surfaceContainerLow,
                    borderColor: mew.subtleBorder,
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Icon(Icons.layers_outlined, size: 18, color: scheme.primary),
                        const SizedBox(width: 10),
                        Expanded(
                          child: Text(
                            t(
                              '同一台服务器支持并存部署 Codex CLI（:8443）、Claude Code（:8445）与 OpenCode（:8447）三个隔离实例，互不干扰。',
                              'Co-host Codex CLI (:8443), Claude Code (:8445), and OpenCode (:8447) as isolated instances on the same server.',
                            ),
                            style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant, height: 1.4),
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ],
            )
          : ListView(
              padding: const EdgeInsets.fromLTRB(16, 10, 16, 40),
              children: [
                EntranceFx(
                  index: 0,
                  child: _NodesTopActionBar(
                    onDeploy: () => _openDeployCenter(context),
                    onConnect: () => _openConnectPage(context),
                  ),
                ),
                if (nodes.length >= 2) ...[
                  const SizedBox(height: 16),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 2),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            t(
                              '已配置 ${nodes.length} 台节点 · $onlineCount 台在线',
                              '${nodes.length} nodes configured · $onlineCount online',
                            ),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: theme.textTheme.labelMedium?.copyWith(
                              color: scheme.onSurfaceVariant,
                              fontWeight: FontWeight.w600,
                            ),
                          ),
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(height: 8),
                ] else
                  const SizedBox(height: 14),
                for (var i = 0; i < nodes.length; i++)
                  EntranceFx(
                    index: i + 1,
                    child: Padding(
                      padding: const EdgeInsets.only(bottom: 12),
                      child: _WorkNodeCard(
                        node: nodes[i],
                        work: work!,
                        syncedProviderCount: settings.work.syncedProvidersFor(nodes[i].id).length,
                        isActive: work.activeNodeId == nodes[i].id,
                        onSelect: () {
                          unawaited(HapticFeedback.selectionClick());
                          work.selectNode(nodes[i].id);
                        },
                        onReconnect: () {
                          unawaited(HapticFeedback.selectionClick());
                          unawaited(work.connectNode(nodes[i].id));
                        },
                        onTap: () => _openDetailPage(context, nodes[i].id),
                      ),
                    ),
                  ),
              ],
            ),
    );
  }
}

class _NodesTopActionBar extends StatelessWidget {
  const _NodesTopActionBar({required this.onDeploy, required this.onConnect});

  final VoidCallback onDeploy;
  final VoidCallback onConnect;

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(
      builder: (context, constraints) {
        final deployCard = _TopActionCard(
          key: const ValueKey('work-nodes-deploy-btn'),
          icon: Icons.rocket_launch_rounded,
          title: t('部署新服务器', 'Deploy New Server'),
          subtitle: t('SSH 自动 / 手动脚本 · Codex / Claude / OpenCode', 'SSH auto / script · Codex / Claude / OpenCode'),
          primary: true,
          onTap: onDeploy,
        );
        final connectCard = _TopActionCard(
          key: const ValueKey('work-nodes-connect-btn'),
          icon: Icons.qr_code_scanner_rounded,
          title: t('连接已有节点', 'Connect Existing Node'),
          subtitle: t('扫码或粘贴配对链接 / 密钥', 'Scan QR or paste pairing URI / secret'),
          primary: false,
          onTap: onConnect,
        );

        if (constraints.maxWidth >= 460) {
          return IntrinsicHeight(
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Expanded(child: deployCard),
                const SizedBox(width: 10),
                Expanded(child: connectCard),
              ],
            ),
          );
        }

        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [deployCard, const SizedBox(height: 8), connectCard],
        );
      },
    );
  }
}

class _TopActionCard extends StatelessWidget {
  const _TopActionCard({
    super.key,
    required this.icon,
    required this.title,
    required this.subtitle,
    required this.primary,
    required this.onTap,
  });

  final IconData icon;
  final String title;
  final String subtitle;
  final bool primary;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.of(context);
    final dark = theme.brightness == Brightness.dark;
    final accent = primary ? scheme.primary : scheme.onSurfaceVariant;

    return MewCard(
      padding: const EdgeInsets.symmetric(horizontal: 13, vertical: 12),
      borderRadius: MewRadius.rLg,
      color: primary
          ? Color.alphaBlend(scheme.primary.withValues(alpha: dark ? 0.14 : 0.07), mew.cardSurface)
          : mew.cardSurface,
      borderColor: primary ? scheme.primary.withValues(alpha: dark ? 0.34 : 0.25) : mew.cardBorder,
      onTap: onTap,
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.center,
        children: [
          IconBadge(icon, color: primary ? scheme.primary : scheme.secondary, size: 38, iconSize: 19),
          const SizedBox(width: 11),
          Expanded(
            child: Column(
              mainAxisAlignment: MainAxisAlignment.center,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.titleSmall?.copyWith(fontWeight: FontWeight.w700),
                ),
                const SizedBox(height: 2),
                Text(
                  subtitle,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: scheme.onSurfaceVariant,
                    fontSize: 11.5,
                    height: 1.3,
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 4),
          Icon(Icons.chevron_right_rounded, size: 19, color: accent.withValues(alpha: 0.72)),
        ],
      ),
    );
  }
}

class _AgentPillBadge extends StatelessWidget {
  const _AgentPillBadge({required this.agent, this.showPort = false});

  final WorkDeployAgent agent;
  final bool showPort;

  @override
  Widget build(BuildContext context) {
    final tint = workDeployAgentColor(context, agent);
    return MewPillBadge(
      label: showPort ? '${agent.displayName} (:${agent.defaultPort})' : agent.displayName,
      icon: _agentIcon(agent),
      color: tint,
      compact: true,
    );
  }
}

class _WorkNodeCard extends StatelessWidget {
  const _WorkNodeCard({
    required this.node,
    required this.work,
    required this.syncedProviderCount,
    required this.isActive,
    required this.onSelect,
    required this.onReconnect,
    required this.onTap,
  });

  final WorkNode node;
  final WorkAppState work;
  final int syncedProviderCount;
  final bool isActive;
  final VoidCallback onSelect;
  final VoidCallback onReconnect;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.of(context);
    final dark = theme.brightness == Brightness.dark;

    final agent = node.deployAgent;
    final connState = work.connectionStateFor(node.id);
    final isOnline =
        connState == WorkConnectionState.connected || connState == WorkConnectionState.degradedSse || node.online;
    final isConnecting =
        connState == WorkConnectionState.connecting ||
        connState == WorkConnectionState.handshaking ||
        connState == WorkConnectionState.syncing ||
        connState == WorkConnectionState.reconnecting;
    final latency = work.latencyFor(node.id) ?? node.latencyMs;
    final packStatus = work.packStatusFor(node.id);
    final versionStatus = work.versionStatusFor(node.id);
    final hasActualUpdate = versionStatus.hasActualUpdate;
    final updateTarget = switch (versionStatus.kind) {
      WorkVersionMismatchKind.cloudUpdateAvailable when versionStatus.cloudVersion.trim().isNotEmpty =>
        formatCleanWorkVersion(versionStatus.cloudVersion),
      WorkVersionMismatchKind.serverOutdatedForClient when versionStatus.clientVersion.trim().isNotEmpty =>
        formatCleanWorkVersion(versionStatus.clientVersion),
      _ => '',
    };
    final packVer = (packStatus != null && packStatus.currentVersion.isNotEmpty)
        ? packStatus.currentVersion
        : node.packVersion;
    final cleanedPackVer = formatCleanWorkVersion(packVer);
    final displayPackVer = cleanedPackVer.startsWith('v') ? cleanedPackVer.substring(1) : cleanedPackVer;
    final rawCliVer = switch (agent) {
      WorkDeployAgent.claude =>
        (packStatus != null && packStatus.claudeVersion.isNotEmpty)
            ? packStatus.claudeVersion
            : (packStatus != null && packStatus.agentCliVersion.isNotEmpty
                  ? packStatus.agentCliVersion
                  : node.activeAgentCliVersion),
      WorkDeployAgent.opencode =>
        (packStatus != null && packStatus.opencodeVersion.isNotEmpty)
            ? packStatus.opencodeVersion
            : (packStatus != null && packStatus.agentCliVersion.isNotEmpty
                  ? packStatus.agentCliVersion
                  : node.activeAgentCliVersion),
      WorkDeployAgent.codex =>
        (packStatus != null && packStatus.codexVersion.isNotEmpty)
            ? packStatus.codexVersion
            : (node.codexVersion.isNotEmpty ? node.codexVersion : node.activeAgentCliVersion),
    };
    final conflicts = work.conflictsFor(node.id);

    final statusColor = isOnline
        ? mew.success
        : isConnecting
        ? mew.warning
        : connState == WorkConnectionState.error
        ? scheme.error
        : scheme.onSurfaceVariant.withValues(alpha: 0.55);

    return MewCard(
      key: ValueKey('work-node-card-${node.id}'),
      padding: const EdgeInsets.all(14),
      borderRadius: MewRadius.rLg,
      borderColor: isActive ? scheme.primary.withValues(alpha: dark ? 0.58 : 0.48) : null,
      onTap: onTap,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          // Row 1: status dot + node name + active/switch/reconnect chip + chevron
          Row(
            children: [
              Container(
                key: ValueKey('work-node-status-dot-${node.id}'),
                width: 9,
                height: 9,
                decoration: BoxDecoration(
                  color: statusColor,
                  shape: BoxShape.circle,
                  boxShadow: isOnline
                      ? [BoxShadow(color: statusColor.withValues(alpha: 0.42), blurRadius: 6, spreadRadius: 0.5)]
                      : null,
                ),
              ),
              const SizedBox(width: 9),
              Expanded(
                child: Text(
                  node.name,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.titleSmall?.copyWith(fontWeight: FontWeight.w700),
                ),
              ),
              const SizedBox(width: 6),
              _NodeCardActionChip(
                key: ValueKey('work-node-select-${node.id}'),
                isActive: isActive,
                isOnline: isOnline,
                isConnecting: isConnecting,
                onSelect: onSelect,
                onReconnect: onReconnect,
              ),
              const SizedBox(width: 2),
              Icon(Icons.chevron_right_rounded, size: 19, color: scheme.onSurfaceVariant.withValues(alpha: 0.65)),
            ],
          ),
          const SizedBox(height: 9),

          // Row 2: color-coded agent badge + monospace host:port + live latency/status
          Wrap(
            spacing: 6,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              _AgentPillBadge(agent: agent),
              Container(
                padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2.5),
                decoration: BoxDecoration(
                  color: mew.codeSurface,
                  borderRadius: MewRadius.rSm,
                  border: Border.all(color: mew.subtleBorder, width: 0.8),
                ),
                child: Text(
                  node.endpointLabel,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.labelSmall?.copyWith(
                    fontFamily: 'monospace',
                    fontFamilyFallback: const ['Menlo', 'Courier'],
                    color: scheme.onSurfaceVariant,
                    fontWeight: FontWeight.w600,
                    height: 1.15,
                  ),
                ),
              ),
              MewPillBadge(
                label: isOnline
                    ? (latency != null ? '${latency}ms' : t('在线', 'Online'))
                    : isConnecting
                    ? t('连接中…', 'Connecting…')
                    : t('离线', 'Offline'),
                color: statusColor,
                dot: true,
                compact: true,
              ),
            ],
          ),

          Padding(
            padding: const EdgeInsets.symmetric(vertical: 10),
            child: Divider(height: 1, thickness: 0.75, color: mew.subtleBorder),
          ),

          // Row 3: security tier, server version (+ optional update badge), CLI version, sync status
          Wrap(
            spacing: 6,
            runSpacing: 6,
            children: [
              MewPillBadge(
                label: node.securityTier.wire,
                color: workSecurityTierColor(context, node.securityTier),
                compact: true,
              ),
              if (displayPackVer.isNotEmpty)
                MewPillBadge(
                  label: 'WorkPack $displayPackVer',
                  icon: Icons.inventory_2_outlined,
                  color: scheme.onSurfaceVariant,
                  compact: true,
                ),
              if (hasActualUpdate)
                MewPillBadge(
                  key: ValueKey('work-node-update-badge-${node.id}'),
                  label: updateTarget.isNotEmpty ? t('有更新 $updateTarget', 'Update $updateTarget') : t('有更新', 'Update'),
                  color: mew.warning,
                  dot: true,
                  compact: true,
                ),
              if (rawCliVer.isNotEmpty)
                MewPillBadge(
                  label: 'CLI ${formatCleanWorkVersion(rawCliVer)}',
                  icon: Icons.code_rounded,
                  color: workDeployAgentColor(context, agent),
                  compact: true,
                ),
              if (syncedProviderCount > 0)
                MewPillBadge(
                  label: t('已同步 $syncedProviderCount 个供应商', '$syncedProviderCount synced'),
                  color: scheme.primary,
                  compact: true,
                )
              else
                MewPillBadge(
                  label: t('未同步模型', 'No models synced'),
                  icon: Icons.sync_rounded,
                  color: mew.warning,
                  compact: true,
                ),
              if (conflicts.isNotEmpty)
                MewPillBadge(
                  label: t('${conflicts.length} 冲突', '${conflicts.length} conflict'),
                  color: scheme.error,
                  dot: true,
                  compact: true,
                ),
            ],
          ),
        ],
      ),
    );
  }
}

class _NodeCardActionChip extends StatelessWidget {
  const _NodeCardActionChip({
    super.key,
    required this.isActive,
    required this.isOnline,
    required this.isConnecting,
    required this.onSelect,
    required this.onReconnect,
  });

  final bool isActive;
  final bool isOnline;
  final bool isConnecting;
  final VoidCallback onSelect;
  final VoidCallback onReconnect;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.of(context);

    final String label;
    final IconData icon;
    final Color bg;
    final Color fg;
    final Color border;
    final VoidCallback? onTap;

    if (isActive && isOnline) {
      label = t('当前使用', 'Active');
      icon = Icons.check_circle_rounded;
      bg = scheme.primary.withValues(alpha: 0.14);
      fg = scheme.primary;
      border = scheme.primary.withValues(alpha: 0.45);
      onTap = null;
    } else if (isActive && isConnecting) {
      label = t('连接中', 'Linking');
      icon = Icons.sync_rounded;
      bg = mew.warning.withValues(alpha: 0.14);
      fg = mew.warning;
      border = mew.warning.withValues(alpha: 0.45);
      onTap = null;
    } else if (isActive) {
      label = t('重连', 'Reconnect');
      icon = Icons.refresh_rounded;
      bg = mew.warning.withValues(alpha: 0.14);
      fg = mew.warning;
      border = mew.warning.withValues(alpha: 0.45);
      onTap = onReconnect;
    } else {
      label = t('切换', 'Switch');
      icon = Icons.swap_horiz_rounded;
      bg = scheme.surfaceContainerLow;
      fg = scheme.onSurface;
      border = mew.cardBorder;
      onTap = onSelect;
    }

    return Material(
      color: bg,
      shape: RoundedRectangleBorder(
        borderRadius: MewRadius.rPill,
        side: BorderSide(color: border, width: 0.85),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3.5),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(icon, size: 12.5, color: fg),
              const SizedBox(width: 4),
              Text(
                label,
                maxLines: 1,
                softWrap: false,
                style: theme.textTheme.labelSmall?.copyWith(color: fg, fontWeight: FontWeight.w700, height: 1.1),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// Pure, distraction-free page for connecting an existing remote MewHub Work
/// node via QR scan / pairing URI or manual endpoint + access secret entry.
/// Complete with quick port chips (`:8443` / `:8445` / `:8447`), collapsible TLS & proxy
/// options, TOFU certificate verification, and initial E2EE sync allowlist.
class WorkNodeConnectPage extends StatefulWidget {
  const WorkNodeConnectPage({super.key});

  @override
  State<WorkNodeConnectPage> createState() => _WorkNodeConnectPageState();
}

class _WorkNodeConnectPageState extends State<WorkNodeConnectPage> {
  final TextEditingController _nameCtrl = TextEditingController();
  final TextEditingController _addressCtrl = TextEditingController();
  final TextEditingController _secretCtrl = TextEditingController();
  final TextEditingController _proxyCtrl = TextEditingController();

  bool _obscureSecret = true;
  bool _useTls = true;
  int _selectedQuickPort = WorkDeployAgent.codex.defaultPort;
  String _selectedProxyMode = ''; // '', 'direct', saved proxy id, or 'custom'
  bool _connecting = false;
  WorkPairPayload? _parsedPair;
  String? _pinnedSpkiPin;
  String? _pinnedShortFingerprint;
  String? _errorText;

  @override
  void dispose() {
    _nameCtrl.dispose();
    _addressCtrl.dispose();
    _secretCtrl.dispose();
    _proxyCtrl.dispose();
    super.dispose();
  }

  void _onAddressChanged() {
    setState(() {
      _parsedPair = null;
      _pinnedSpkiPin = null;
      _pinnedShortFingerprint = null;
      final raw = _addressCtrl.text.trim();
      if (raw.isNotEmpty) {
        _selectedQuickPort = parseWorkNodeEndpoint(raw, defaultTls: _useTls, defaultPort: _selectedQuickPort).port;
      }
    });
  }

  Future<void> _scanPairingQr() async {
    final code = await Navigator.of(context).push<String>(MaterialPageRoute(builder: (_) => const QrScanPage()));
    if (code == null || !mounted) return;
    _applyPairUri(code);
  }

  Future<void> _pastePairingUri() async {
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final raw = data?.text?.trim() ?? '';
    if (raw.isEmpty) {
      if (mounted) toast(context, t('剪贴板为空', 'Clipboard is empty'), error: true);
      return;
    }
    _applyPairUri(raw);
  }

  void _applyPairUri(String raw) {
    try {
      final payload = parsePairUri(raw);
      unawaited(HapticFeedback.selectionClick());
      setState(() {
        _errorText = null;
        _parsedPair = payload;
        if (payload.nodeName.isNotEmpty) {
          _nameCtrl.text = payload.nodeName;
        }
        final host = payload.resolvedAddress;
        final port = payload.resolvedPort;
        _useTls = payload.resolvedUseTls;
        _selectedQuickPort = port;
        if (host.isNotEmpty) {
          final formattedHost = host.contains(':') && !host.startsWith('[') ? '[$host]' : host;
          final isDefaultPort = (_useTls && port == 443) || (!_useTls && port == 80);
          _addressCtrl.text = isDefaultPort ? '${_useTls ? 'https' : 'http'}://$formattedHost' : '$formattedHost:$port';
        }
        if (payload.accessSecret.isNotEmpty) {
          _secretCtrl.text = payload.accessSecret;
        }
        _pinnedSpkiPin = payload.normalizedCertPin.isEmpty ? null : payload.normalizedCertPin;
        _pinnedShortFingerprint = payload.shortFingerprint.isEmpty ? null : payload.shortFingerprint;
      });
      toast(context, t('已从配对链接自动填入连接信息', 'Filled server pairing details'));
    } catch (e) {
      setState(() => _errorText = t('配对二维码格式无效：$e', 'Invalid pairing QR URI: $e'));
      toast(context, t('未识别为 mewhub://pair/v1 配对码', 'Not a valid mewhub://pair/v1 URI'), error: true);
    }
  }

  void _selectQuickPort(int port) {
    unawaited(HapticFeedback.selectionClick());
    final current = _addressCtrl.text;
    final updated = applyWorkNodePort(current, port);
    final switchingOffPair = _parsedPair != null && _parsedPair!.resolvedPort != port;
    var clearedPairFields = false;
    setState(() {
      _selectedQuickPort = port;
      _errorText = null;
      if (updated.isNotEmpty) {
        _addressCtrl.text = updated;
        _addressCtrl.selection = TextSelection.collapsed(offset: updated.length);
      }
      if (switchingOffPair) {
        final pair = _parsedPair!;
        if (pair.accessSecret.isNotEmpty && _secretCtrl.text == pair.accessSecret) {
          _secretCtrl.clear();
          clearedPairFields = true;
        }
        if (pair.nodeName.isNotEmpty && _nameCtrl.text == pair.nodeName) {
          _nameCtrl.clear();
          clearedPairFields = true;
        }
        if (_pinnedSpkiPin != null || _pinnedShortFingerprint != null) {
          clearedPairFields = true;
        }
        _parsedPair = null;
        _pinnedSpkiPin = null;
        _pinnedShortFingerprint = null;
      }
    });
    if (switchingOffPair && clearedPairFields && mounted) {
      toast(
        context,
        t('已切换端口，已清除原配对链接的密钥、名称与 TLS 指纹', 'Switched port; cleared secret, name & TLS pin from previous pair URI'),
      );
    }
  }

  Future<void> _pasteSecret() async {
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    if (!mounted) return;
    final raw = data?.text?.trim() ?? '';
    if (raw.isEmpty) {
      toast(context, t('剪贴板为空', 'Clipboard is empty'), error: true);
      return;
    }
    if (raw.startsWith('mewhub://pair')) {
      _applyPairUri(raw);
      return;
    }
    unawaited(HapticFeedback.selectionClick());
    setState(() {
      _secretCtrl.text = raw;
      _errorText = null;
    });
    toast(context, t('已粘贴访问密钥', 'Pasted access secret'));
  }

  ({ProxyConfig? proxy, bool direct, String clientProxyId, bool isNewCustom, String? error}) _resolveClientProxy(
    AppSettings settings,
  ) {
    final rawProxy = _proxyCtrl.text.trim();
    if (_selectedProxyMode == 'direct') {
      return (proxy: null, direct: true, clientProxyId: 'direct', isNewCustom: false, error: null);
    }
    if (_selectedProxyMode.isNotEmpty && _selectedProxyMode != 'custom') {
      for (final p in settings.proxies) {
        if (p.id == _selectedProxyMode) {
          return (proxy: p, direct: false, clientProxyId: p.id, isNewCustom: false, error: null);
        }
      }
    }
    if (rawProxy.isEmpty) {
      return (proxy: null, direct: false, clientProxyId: '', isNewCustom: false, error: null);
    }
    try {
      ProxyEndpoint.parse(rawProxy);
    } on FormatException catch (e) {
      return (
        proxy: null,
        direct: false,
        clientProxyId: '',
        isNewCustom: false,
        error: t('客户端代理格式无效：${e.message}', 'Invalid client proxy URL: ${e.message}'),
      );
    }
    for (final p in settings.proxies) {
      if (p.url.trim() == rawProxy) {
        return (proxy: p, direct: false, clientProxyId: p.id, isNewCustom: false, error: null);
      }
    }
    final customProxy = ProxyConfig(url: rawProxy);
    return (proxy: customProxy, direct: false, clientProxyId: customProxy.id, isNewCustom: true, error: null);
  }

  Future<void> _testAndConnect() async {
    if (_connecting) return;
    final work = maybeReadWorkState(context);
    if (work == null) {
      toast(context, t('远端工作模块尚未初始化', 'Work Mode state is unavailable'), error: true);
      return;
    }

    final rawAddress = _addressCtrl.text.trim();
    final secret = _secretCtrl.text.trim();
    final name = _nameCtrl.text.trim();

    if (rawAddress.isEmpty) {
      setState(() => _errorText = t('请填写服务器地址（IP:端口 或 域名）', 'Enter server address (IP:port or domain)'));
      return;
    }
    if (secret.isEmpty) {
      setState(() => _errorText = t('请填写访问密钥（mew_live_...）', 'Enter the access secret (mew_live_...)'));
      return;
    }

    final parsed = parseWorkNodeEndpoint(rawAddress, defaultTls: _useTls, defaultPort: _selectedQuickPort);
    if (parsed.address.isEmpty) {
      setState(() => _errorText = t('服务器地址格式无效', 'Invalid server address'));
      return;
    }

    final store = context.read<SettingsStore>();
    final proxyChoice = _resolveClientProxy(store.value);
    if (proxyChoice.error != null) {
      setState(() => _errorText = proxyChoice.error);
      return;
    }

    final activePairHint = _parsedPair;

    setState(() {
      _connecting = true;
      _errorText = null;
    });

    try {
      var result = await work.probeAndAddNode(
        address: parsed.address,
        accessSecret: secret,
        port: parsed.port,
        useTls: parsed.useTls,
        expectedSpkiPin: _pinnedSpkiPin,
        name: name.isEmpty ? null : name,
        proxy: proxyChoice.proxy,
        direct: proxyChoice.direct,
        clientProxyId: proxyChoice.clientProxyId,
      );

      if (!mounted) return;

      if (result.requiresTofuConfirmation) {
        final accepted = await _showTofuDialog(
          shortFingerprint: result.shortFingerprint,
          fullSpkiPin: result.observedSpkiPin,
          latencyMs: result.latencyMs,
          endpoint: '${parsed.address}:${parsed.port}',
        );
        if (!accepted || !mounted) {
          setState(() => _connecting = false);
          return;
        }
        result = await work.probeAndAddNode(
          address: parsed.address,
          accessSecret: secret,
          port: parsed.port,
          useTls: parsed.useTls,
          expectedSpkiPin: result.observedSpkiPin,
          name: name.isEmpty ? null : name,
          proxy: proxyChoice.proxy,
          direct: proxyChoice.direct,
          clientProxyId: proxyChoice.clientProxyId,
        );
      }

      if (!mounted) return;
      var addedNode = result.node;
      if (addedNode == null) {
        setState(() => _errorText = t('连接未返回有效节点信息，请重试', 'Server did not return node metadata'));
        return;
      }

      if (proxyChoice.isNewCustom && proxyChoice.proxy != null) {
        store.upsertProxy(proxyChoice.proxy!);
      }

      // Preserve explicit agent hint from the parsed pairing URI if an older server omits it.
      if (activePairHint != null) {
        final hasPairHint =
            activePairHint.agentKind.trim().isNotEmpty ||
            activePairHint.engineId.trim().isNotEmpty ||
            WorkDeployAgent.fromPort(activePairHint.resolvedPort) != WorkDeployAgent.codex;
        final capsHaveAgent =
            (result.capabilities?.agentKind.trim().isNotEmpty ?? false) ||
            (result.capabilities?.defaultEngineId.trim().isNotEmpty ?? false);
        if (hasPairHint && !capsHaveAgent) {
          addedNode = addedNode.copyWith(
            agentKind: activePairHint.resolvedAgentKind,
            defaultEngineId: activePairHint.resolvedEngineId,
          );
          await work.saveNode(addedNode);
        }
      }

      if (!mounted) return;
      unawaited(HapticFeedback.mediumImpact());
      toast(
        context,
        t(
          '已成功连接「${addedNode.name}」${result.latencyMs != null ? '（${result.latencyMs}ms）' : ''}',
          'Connected to "${addedNode.name}"${result.latencyMs != null ? ' (${result.latencyMs}ms)' : ''}',
        ),
      );

      await _showInitialSyncAllowlistDialog(work, addedNode);
      if (mounted) {
        Navigator.of(context).pop(addedNode);
      }
    } catch (e) {
      if (mounted) {
        setState(() => _errorText = '$e');
        toast(context, t('连接失败：$e', 'Connection failed: $e'), error: true);
      }
    } finally {
      if (mounted) setState(() => _connecting = false);
    }
  }

  Future<bool> _showTofuDialog({
    required String shortFingerprint,
    required String fullSpkiPin,
    required String endpoint,
    int? latencyMs,
  }) async {
    final confirmed = await showDialog<bool>(
      context: context,
      barrierDismissible: false,
      builder: (ctx) {
        final theme = Theme.of(ctx);
        final scheme = theme.colorScheme;
        final mew = MewThemeColors.of(ctx);
        return AlertDialog(
          key: const ValueKey('work-tofu-dialog'),
          icon: IconBadge(Icons.verified_user_outlined, color: mew.warning, size: 44, iconSize: 24),
          title: Text(t('核对自签证书指纹（TOFU）', 'Verify Self-Signed Certificate')),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Text(
                  t(
                    '目标服务器 $endpoint 使用自签名 TLS 证书。请对照服务器 SSH 终端输出的短指纹（运行 mewhubctl pair 可再次查看），确认一致后再信任并固定指纹：',
                    'Server $endpoint uses a self-signed TLS certificate. Verify the short fingerprint below matches your server terminal ("mewhubctl pair") before pinning it:',
                  ),
                  style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant, height: 1.45),
                ),
                const SizedBox(height: 14),
                Container(
                  padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 14),
                  decoration: BoxDecoration(
                    color: mew.codeSurface,
                    borderRadius: MewRadius.rMd,
                    border: Border.all(color: scheme.primary.withValues(alpha: 0.35), width: 1.1),
                  ),
                  child: Column(
                    children: [
                      Text(
                        t('证书短指纹', 'Short Fingerprint'),
                        style: theme.textTheme.labelSmall?.copyWith(color: scheme.onSurfaceVariant),
                      ),
                      const SizedBox(height: 6),
                      SelectableText(
                        shortFingerprint,
                        key: const ValueKey('work-tofu-short-fingerprint'),
                        textAlign: TextAlign.center,
                        style: theme.textTheme.titleMedium?.copyWith(
                          fontFamily: 'monospace',
                          fontFamilyFallback: const ['Menlo', 'Courier'],
                          fontWeight: FontWeight.w800,
                          letterSpacing: 1.1,
                          color: scheme.primary,
                        ),
                      ),
                      if (latencyMs != null) ...[
                        const SizedBox(height: 6),
                        MewPillBadge(label: t('探测延迟 ${latencyMs}ms', 'Probe ${latencyMs}ms'), compact: true),
                      ],
                    ],
                  ),
                ),
                const SizedBox(height: 10),
                Text(
                  'SPKI SHA-256: $fullSpkiPin',
                  style: theme.textTheme.labelSmall?.copyWith(
                    fontFamily: 'monospace',
                    color: scheme.onSurfaceVariant.withValues(alpha: 0.8),
                    fontSize: 10.5,
                  ),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(
              key: const ValueKey('work-tofu-cancel-btn'),
              onPressed: () => Navigator.pop(ctx, false),
              child: Text(t('取消', 'Cancel')),
            ),
            FilledButton.icon(
              key: const ValueKey('work-tofu-confirm-btn'),
              onPressed: () => Navigator.pop(ctx, true),
              icon: const Icon(Icons.verified_rounded, size: 18),
              label: Text(t('指纹一致，信任并绑定', 'Matches — Trust & Bind')),
            ),
          ],
        );
      },
    );
    return confirmed ?? false;
  }

  Future<void> _showInitialSyncAllowlistDialog(WorkAppState work, WorkNode node) async {
    final store = context.read<SettingsStore>();
    final settings = store.value;
    final enabledProviders = settings.providers.where((p) => p.enabled).toList();
    final enabledMcps = settings.mcpServers.where((m) => m.enabled).toList();

    final selectedProviders = <String>{
      for (final p in enabledProviders)
        if (p.keys.isNotEmpty) p.id,
    };
    final selectedMcps = <String>{for (final m in enabledMcps) m.id};
    var syncSearch = settings.currentSearch != null;
    var syncPrompts = settings.customPromptTemplates.isNotEmpty;

    final shouldSync = await showDialog<bool>(
      context: context,
      barrierDismissible: false,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setDialogState) {
          final theme = Theme.of(ctx);
          final scheme = theme.colorScheme;
          return AlertDialog(
            key: const ValueKey('work-initial-sync-dialog'),
            title: Text(t('首次配置加密同步白名单', 'Initial E2EE Config Sync')),
            content: SizedBox(
              width: double.maxFinite,
              child: ConstrainedBox(
                constraints: const BoxConstraints(maxHeight: 380),
                child: SingleChildScrollView(
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        t(
                          '勾选需要同步到「${node.name}」的本地模型供应商与扩展工具。仅勾选项目会通过端到端加密上传。',
                          'Choose which local providers and tools to sync to "${node.name}". Only checked items are uploaded via E2EE.',
                        ),
                        style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant, height: 1.4),
                      ),
                      const SizedBox(height: 10),
                      if (enabledProviders.isNotEmpty) ...[
                        Text(
                          t('已启用供应商', 'Enabled providers'),
                          style: theme.textTheme.labelMedium?.copyWith(
                            color: scheme.primary,
                            fontWeight: FontWeight.w700,
                          ),
                        ),
                        const SizedBox(height: 4),
                        for (final p in enabledProviders)
                          CheckboxListTile(
                            key: ValueKey('initial-sync-provider-${p.id}'),
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            secondary: ProviderLogo(provider: p, size: 28),
                            title: Text(p.name, maxLines: 1, overflow: TextOverflow.ellipsis),
                            subtitle: Text(
                              p.keys.isNotEmpty
                                  ? t(
                                      '${p.keys.length} 个 Key · ${p.models.length} 模型',
                                      '${p.keys.length} key(s) · ${p.models.length} models',
                                    )
                                  : t('尚未填 API Key', 'No API key yet'),
                            ),
                            value: selectedProviders.contains(p.id),
                            onChanged: (v) => setDialogState(() {
                              if (v == true) {
                                selectedProviders.add(p.id);
                              } else {
                                selectedProviders.remove(p.id);
                              }
                            }),
                          ),
                      ],
                      if (enabledMcps.isNotEmpty) ...[
                        const SizedBox(height: 8),
                        Text(
                          'MCP',
                          style: theme.textTheme.labelMedium?.copyWith(
                            color: scheme.primary,
                            fontWeight: FontWeight.w700,
                          ),
                        ),
                        for (final m in enabledMcps)
                          CheckboxListTile(
                            key: ValueKey('initial-sync-mcp-${m.id}'),
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            title: Text(m.name, maxLines: 1, overflow: TextOverflow.ellipsis),
                            subtitle: Text(m.url, maxLines: 1, overflow: TextOverflow.ellipsis),
                            value: selectedMcps.contains(m.id),
                            onChanged: (v) => setDialogState(() {
                              if (v == true) {
                                selectedMcps.add(m.id);
                              } else {
                                selectedMcps.remove(m.id);
                              }
                            }),
                          ),
                      ],
                      const Divider(height: 16),
                      CheckboxListTile(
                        dense: true,
                        contentPadding: EdgeInsets.zero,
                        title: Text(t('同步联网搜索配置', 'Sync web search')),
                        value: syncSearch,
                        onChanged: (v) => setDialogState(() => syncSearch = v ?? false),
                      ),
                      CheckboxListTile(
                        dense: true,
                        contentPadding: EdgeInsets.zero,
                        title: Text(t('同步快捷指令与助手技能', 'Sync prompts & assistant skills')),
                        value: syncPrompts,
                        onChanged: (v) => setDialogState(() => syncPrompts = v ?? false),
                      ),
                    ],
                  ),
                ),
              ),
            ),
            actions: [
              TextButton(
                key: const ValueKey('work-initial-sync-skip-btn'),
                onPressed: () => Navigator.pop(ctx, false),
                child: Text(t('稍后配置', 'Skip for now')),
              ),
              FilledButton.icon(
                key: const ValueKey('work-initial-sync-confirm-btn'),
                onPressed: () => Navigator.pop(ctx, true),
                icon: const Icon(Icons.lock_outline_rounded, size: 17),
                label: Text(t('一键加密同步', 'Encrypt & Sync')),
              ),
            ],
          );
        },
      ),
    );

    if (shouldSync != true || !mounted) return;

    store.update((s) {
      final providersMap = Map<String, List<String>>.from(s.work.syncedProvidersByNode)
        ..[node.id] = selectedProviders.toList();
      final mcpMap = Map<String, List<String>>.from(s.work.syncedMcpByNode)..[node.id] = selectedMcps.toList();
      final searchMap = Map<String, bool>.from(s.work.syncSearchByNode)..[node.id] = syncSearch;
      final promptsMap = Map<String, bool>.from(s.work.syncPromptsByNode)..[node.id] = syncPrompts;
      return s.copyWith(
        work: s.work.copyWith(
          syncedProvidersByNode: providersMap,
          syncedMcpByNode: mcpMap,
          syncSearchByNode: searchMap,
          syncPromptsByNode: promptsMap,
        ),
      );
    });

    try {
      final syncRes = await work.syncNodeNow(node.id, fullSnapshot: true);
      if (mounted) {
        toast(
          context,
          t(
            '已完成首次加密同步（推送 ${syncRes.pushedEntityCount} 项）',
            'Initial encrypted sync complete (${syncRes.pushedEntityCount} items)',
          ),
        );
      }
    } catch (e) {
      if (mounted) {
        toast(context, t('白名单已保存，但首次推送失败（稍后可重试）：$e', 'Allowlist saved; initial sync failed: $e'), error: true);
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final settings = context.watch<SettingsStore>().value;
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.of(context);
    final dark = theme.brightness == Brightness.dark;
    final currentPort = _addressCtrl.text.trim().isEmpty
        ? _selectedQuickPort
        : parseWorkNodeEndpoint(_addressCtrl.text, defaultTls: _useTls, defaultPort: _selectedQuickPort).port;
    final parsedPair = _parsedPair;

    return Scaffold(
      appBar: AppBar(
        title: Text(t('连接已有节点', 'Connect existing node')),
        actions: [
          IconButton(
            tooltip: t('部署教程', 'Deployment guide'),
            icon: const Icon(Icons.menu_book_outlined),
            onPressed: () =>
                openWorkExternalUrl(context, tutorialUrl, errorLabel: t('无法打开部署教程', 'Could not open deployment guide')),
          ),
        ],
      ),
      body: ListView(
        padding: const EdgeInsets.fromLTRB(16, 10, 16, 44),
        children: [
          // Card 1: Quick pairing (recommended)
          EntranceFx(
            index: 0,
            child: Container(
              padding: const EdgeInsets.all(16),
              decoration: BoxDecoration(
                gradient: LinearGradient(
                  begin: Alignment.topLeft,
                  end: Alignment.bottomRight,
                  colors: [
                    scheme.primaryContainer.withValues(alpha: dark ? 0.42 : 0.62),
                    mew.cardSurface,
                  ],
                ),
                borderRadius: MewRadius.rLg,
                border: Border.all(color: scheme.primary.withValues(alpha: dark ? 0.30 : 0.22)),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      IconBadge(Icons.qr_code_scanner_rounded, color: scheme.primary),
                      const SizedBox(width: 12),
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              t('快速配对（推荐）', 'Quick Pairing (Recommended)'),
                              style: theme.textTheme.titleSmall?.copyWith(fontWeight: FontWeight.w700),
                            ),
                            const SizedBox(height: 2),
                            Text(
                              t(
                                '自动填入地址、访问密钥、Agent 类型与 TLS 指纹',
                                'Auto-fills endpoint, secret, agent type & TLS fingerprint',
                              ),
                              style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant),
                            ),
                          ],
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 14),
                  LayoutBuilder(
                    builder: (context, constraints) {
                      final scanBtn = FilledButton.icon(
                        key: const ValueKey('work-connect-scan-qr-btn'),
                        onPressed: _connecting ? null : _scanPairingQr,
                        icon: const Icon(Icons.qr_code_scanner_rounded, size: 18),
                        label: Text(t('扫描终端二维码', 'Scan terminal QR'), maxLines: 1, overflow: TextOverflow.ellipsis),
                      );
                      final pasteBtn = _supportsQrScanner
                          ? OutlinedButton.icon(
                              key: const ValueKey('work-connect-paste-uri-btn'),
                              onPressed: _connecting ? null : _pastePairingUri,
                              icon: const Icon(Icons.content_paste_go_rounded, size: 17),
                              label: Text(t('粘贴配对链接', 'Paste pair URI'), maxLines: 1, overflow: TextOverflow.ellipsis),
                            )
                          : FilledButton.icon(
                              key: const ValueKey('work-connect-paste-uri-btn'),
                              onPressed: _connecting ? null : _pastePairingUri,
                              icon: const Icon(Icons.content_paste_go_rounded, size: 17),
                              label: Text(t('粘贴配对链接', 'Paste pair URI'), maxLines: 1, overflow: TextOverflow.ellipsis),
                            );

                      if (!_supportsQrScanner) {
                        return SizedBox(width: double.infinity, child: pasteBtn);
                      }
                      if (constraints.maxWidth >= 320) {
                        return Row(
                          children: [
                            Expanded(child: scanBtn),
                            const SizedBox(width: 8),
                            Expanded(child: pasteBtn),
                          ],
                        );
                      }
                      return Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [scanBtn, const SizedBox(height: 8), pasteBtn],
                      );
                    },
                  ),
                  if (parsedPair != null) ...[
                    const SizedBox(height: 12),
                    _ParsedPairPreviewCard(payload: parsedPair, shortFingerprint: _pinnedShortFingerprint),
                  ],
                ],
              ),
            ),
          ),
          const SizedBox(height: 14),

          // Card 2: Manual connection form
          SettingsGroup(
            index: 1,
            padding: EdgeInsets.zero,
            title: t('手动填写连接信息', 'Manual connection'),
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(14, 12, 14, 8),
                child: TextField(
                  key: const ValueKey('work-connect-address-field'),
                  controller: _addressCtrl,
                  autocorrect: false,
                  keyboardType: TextInputType.url,
                  textInputAction: TextInputAction.next,
                  decoration: InputDecoration(
                    labelText: t('服务器地址', 'Server address'),
                    hintText: 'work.example.com:$_selectedQuickPort',
                    helperText: t('支持 IP:端口、域名或完整 URL', 'Supports IP:port, domain, or full URL'),
                    prefixIcon: const Icon(Icons.public_rounded, size: 20),
                    prefixIconConstraints: const BoxConstraints(minWidth: 42, minHeight: 40),
                  ),
                  onChanged: (_) => _onAddressChanged(),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(14, 0, 14, 10),
                child: Wrap(
                  spacing: 8,
                  runSpacing: 6,
                  children: [
                    _QuickPortChip(
                      key: const ValueKey('work-connect-port-8443'),
                      agent: WorkDeployAgent.codex,
                      selected: currentPort == WorkDeployAgent.codex.defaultPort,
                      onTap: () => _selectQuickPort(WorkDeployAgent.codex.defaultPort),
                    ),
                    _QuickPortChip(
                      key: const ValueKey('work-connect-port-8445'),
                      agent: WorkDeployAgent.claude,
                      selected: currentPort == WorkDeployAgent.claude.defaultPort,
                      onTap: () => _selectQuickPort(WorkDeployAgent.claude.defaultPort),
                    ),
                    _QuickPortChip(
                      key: const ValueKey('work-connect-port-8447'),
                      agent: WorkDeployAgent.opencode,
                      selected: currentPort == WorkDeployAgent.opencode.defaultPort,
                      onTap: () => _selectQuickPort(WorkDeployAgent.opencode.defaultPort),
                    ),
                  ],
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(14, 2, 14, 8),
                child: TextField(
                  key: const ValueKey('work-connect-secret-field'),
                  controller: _secretCtrl,
                  obscureText: _obscureSecret,
                  autocorrect: false,
                  enableSuggestions: false,
                  textInputAction: TextInputAction.next,
                  decoration: InputDecoration(
                    labelText: t('访问密钥 (Access Secret)', 'Access secret'),
                    hintText: 'mew_live_...',
                    prefixIcon: const Icon(Icons.key_rounded, size: 20),
                    prefixIconConstraints: const BoxConstraints(minWidth: 42, minHeight: 40),
                    suffixIconConstraints: const BoxConstraints(minWidth: 0, minHeight: 0),
                    suffixIcon: Padding(
                      padding: const EdgeInsets.only(right: 4),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          IconButton(
                            tooltip: t('粘贴', 'Paste'),
                            visualDensity: VisualDensity.compact,
                            padding: EdgeInsets.zero,
                            constraints: const BoxConstraints(minWidth: 34, minHeight: 34),
                            icon: const Icon(Icons.content_paste_rounded, size: 18),
                            onPressed: _pasteSecret,
                          ),
                          IconButton(
                            tooltip: _obscureSecret ? t('显示', 'Show') : t('隐藏', 'Hide'),
                            visualDensity: VisualDensity.compact,
                            padding: EdgeInsets.zero,
                            constraints: const BoxConstraints(minWidth: 34, minHeight: 34),
                            icon: Icon(
                              _obscureSecret ? Icons.visibility_outlined : Icons.visibility_off_outlined,
                              size: 18,
                            ),
                            onPressed: () => setState(() => _obscureSecret = !_obscureSecret),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(14, 4, 14, 8),
                child: TextField(
                  key: const ValueKey('work-connect-name-field'),
                  controller: _nameCtrl,
                  textInputAction: TextInputAction.done,
                  decoration: InputDecoration(
                    labelText: t('节点名称（可选）', 'Node name (optional)'),
                    hintText: t('例如：东京 VPS / 家用工作站', 'e.g. Tokyo VPS / Home Rig'),
                    prefixIcon: const Icon(Icons.label_outline_rounded, size: 20),
                    prefixIconConstraints: const BoxConstraints(minWidth: 42, minHeight: 40),
                  ),
                  onSubmitted: (_) => unawaited(_testAndConnect()),
                ),
              ),
              Divider(height: 1, thickness: 0.75, color: mew.subtleBorder),
              Theme(
                data: theme.copyWith(dividerColor: Colors.transparent),
                child: ExpansionTile(
                  key: const ValueKey('work-connect-advanced-tile'),
                  tilePadding: const EdgeInsets.symmetric(horizontal: 14),
                  childrenPadding: const EdgeInsets.fromLTRB(14, 0, 14, 12),
                  leading: Icon(Icons.tune_rounded, size: 20, color: scheme.onSurfaceVariant),
                  title: Text(
                    t('高级连接选项', 'Advanced connection options'),
                    style: theme.textTheme.bodyMedium?.copyWith(fontWeight: FontWeight.w600),
                  ),
                  subtitle: Text(
                    t('TLS 加密与客户端代理设置', 'TLS encryption & client proxy'),
                    style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant, fontSize: 11.5),
                  ),
                  children: [
                    SwitchListTile(
                      key: const ValueKey('work-connect-tls-switch'),
                      contentPadding: EdgeInsets.zero,
                      dense: true,
                      title: Text(t('启用 HTTPS / TLS 加密', 'Enable HTTPS / TLS encryption')),
                      subtitle: Text(
                        t('显式填写 http:// 或 https:// 时以 URL 协议为准', 'Explicit URL scheme overrides this toggle'),
                        style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant, fontSize: 11.5),
                      ),
                      value: _useTls,
                      onChanged: (value) => setState(() => _useTls = value),
                    ),
                    const SizedBox(height: 8),
                    if (settings.proxies.isNotEmpty) ...[
                      Align(
                        alignment: Alignment.centerLeft,
                        child: Wrap(
                          spacing: 6,
                          runSpacing: 6,
                          children: [
                            ChoiceChip(
                              label: Text(t('自动', 'Auto')),
                              selected: _selectedProxyMode.isEmpty,
                              visualDensity: VisualDensity.compact,
                              onSelected: (_) => setState(() {
                                _selectedProxyMode = '';
                                _proxyCtrl.clear();
                              }),
                            ),
                            ChoiceChip(
                              label: Text(t('直连', 'Direct')),
                              selected: _selectedProxyMode == 'direct',
                              visualDensity: VisualDensity.compact,
                              onSelected: (_) => setState(() {
                                _selectedProxyMode = 'direct';
                                _proxyCtrl.clear();
                              }),
                            ),
                            for (final proxy in settings.proxies)
                              ChoiceChip(
                                label: Text(proxy.displayName, maxLines: 1, overflow: TextOverflow.ellipsis),
                                selected: _selectedProxyMode == proxy.id,
                                visualDensity: VisualDensity.compact,
                                onSelected: (_) => setState(() {
                                  _selectedProxyMode = proxy.id;
                                  _proxyCtrl.text = proxy.url;
                                }),
                              ),
                          ],
                        ),
                      ),
                      const SizedBox(height: 8),
                    ],
                    TextField(
                      key: const ValueKey('work-connect-proxy-field'),
                      controller: _proxyCtrl,
                      autocorrect: false,
                      keyboardType: TextInputType.url,
                      decoration: InputDecoration(
                        labelText: t('客户端连接代理 (HTTP / SOCKS5)', 'Client proxy (HTTP / SOCKS5)'),
                        hintText: 'http://127.0.0.1:7890',
                        prefixIcon: const Icon(Icons.vpn_lock_outlined, size: 20),
                        prefixIconConstraints: const BoxConstraints(minWidth: 42, minHeight: 40),
                      ),
                      onChanged: (value) {
                        setState(() {
                          _selectedProxyMode = value.trim().isEmpty ? '' : 'custom';
                          _errorText = null;
                        });
                      },
                    ),
                  ],
                ),
              ),
              if (_errorText != null)
                Padding(
                  padding: const EdgeInsets.fromLTRB(14, 0, 14, 8),
                  child: Text(_errorText!, style: theme.textTheme.bodySmall?.copyWith(color: scheme.error)),
                ),
              Padding(
                padding: const EdgeInsets.fromLTRB(14, 6, 14, 14),
                child: SizedBox(
                  width: double.infinity,
                  child: FilledButton.icon(
                    key: const ValueKey('work-connect-submit-btn'),
                    style: FilledButton.styleFrom(padding: const EdgeInsets.symmetric(vertical: 13)),
                    onPressed: _connecting ? null : _testAndConnect,
                    icon: _connecting
                        ? const SizedBox(width: 17, height: 17, child: CircularProgressIndicator(strokeWidth: 2))
                        : const Icon(Icons.bolt_rounded, size: 19),
                    label: Text(
                      _connecting ? t('正在测试并连接…', 'Testing & connecting…') : t('测试并安全连接', 'Test & Securely Connect'),
                    ),
                  ),
                ),
              ),
            ],
          ),

          const SizedBox(height: 14),
          // Bottom helper card linking to Server Deployment Center
          EntranceFx(
            index: 2,
            child: MewCard(
              key: const ValueKey('work-connect-goto-deploy-btn'),
              padding: const EdgeInsets.all(14),
              borderRadius: MewRadius.rLg,
              color: scheme.surfaceContainerLow,
              borderColor: mew.cardBorder,
              onTap: () => Navigator.of(context).pushNamed('/work/deploy'),
              child: Row(
                children: [
                  IconBadge(Icons.rocket_launch_outlined, color: scheme.primary, size: 38, iconSize: 19),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          t('还没有在云电脑安装服务端？', "Haven't installed the server yet?"),
                          style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant),
                        ),
                        const SizedBox(height: 2),
                        Text(
                          t('前往服务器部署中心（SSH 自动部署 / 手动脚本）', 'Open Server Deployment Center (SSH / Script)'),
                          style: theme.textTheme.titleSmall?.copyWith(
                            fontWeight: FontWeight.w700,
                            color: scheme.primary,
                            fontSize: 13.5,
                          ),
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(width: 6),
                  Icon(Icons.arrow_forward_rounded, size: 18, color: scheme.primary),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _ParsedPairPreviewCard extends StatelessWidget {
  const _ParsedPairPreviewCard({required this.payload, required this.shortFingerprint});

  final WorkPairPayload payload;
  final String? shortFingerprint;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.of(context);
    final agent = WorkDeployAgent.fromEngineId(payload.resolvedEngineId);
    final host = payload.resolvedAddress;
    final port = payload.resolvedPort;
    final endpoint = host.isEmpty
        ? ':$port'
        : (host.contains(':') && !host.startsWith('[') ? '[$host]:$port' : '$host:$port');
    final displayName = payload.nodeName.trim().isNotEmpty ? payload.nodeName.trim() : endpoint;
    final fp = (shortFingerprint ?? '').trim();

    return Container(
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: mew.cardSurface,
        borderRadius: MewRadius.rMd,
        border: Border.all(color: mew.success.withValues(alpha: 0.42), width: 1),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.check_circle_rounded, size: 16, color: mew.success),
              const SizedBox(width: 6),
              Expanded(
                child: Text(
                  t('已解析配对信息', 'Pairing details ready'),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.labelMedium?.copyWith(color: mew.success, fontWeight: FontWeight.w700),
                ),
              ),
            ],
          ),
          const SizedBox(height: 8),
          Text(
            displayName,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: theme.textTheme.titleSmall?.copyWith(fontWeight: FontWeight.w700),
          ),
          const SizedBox(height: 6),
          Wrap(
            spacing: 6,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              _AgentPillBadge(agent: agent),
              Container(
                padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2.5),
                decoration: BoxDecoration(
                  color: mew.codeSurface,
                  borderRadius: MewRadius.rSm,
                  border: Border.all(color: mew.subtleBorder, width: 0.8),
                ),
                child: Text(
                  endpoint,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.labelSmall?.copyWith(
                    fontFamily: 'monospace',
                    fontFamilyFallback: const ['Menlo', 'Courier'],
                    color: scheme.onSurfaceVariant,
                    fontWeight: FontWeight.w600,
                    height: 1.15,
                  ),
                ),
              ),
              if (fp.isNotEmpty)
                MewPillBadge(
                  key: const ValueKey('work-connect-pinned-fp-badge'),
                  label: t('TLS 指纹 $fp', 'TLS $fp'),
                  icon: Icons.verified_user_outlined,
                  color: mew.success,
                  compact: true,
                ),
            ],
          ),
        ],
      ),
    );
  }
}

class _QuickPortChip extends StatelessWidget {
  const _QuickPortChip({super.key, required this.agent, required this.selected, required this.onTap});

  final WorkDeployAgent agent;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.of(context);
    final dark = theme.brightness == Brightness.dark;
    final tint = workDeployAgentColor(context, agent);

    return Material(
      color: selected ? tint.withValues(alpha: dark ? 0.22 : 0.13) : scheme.surfaceContainerLow,
      shape: RoundedRectangleBorder(
        borderRadius: MewRadius.rPill,
        side: BorderSide(color: selected ? tint.withValues(alpha: 0.65) : mew.cardBorder, width: selected ? 1.1 : 0.85),
      ),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(_agentIcon(agent), size: 13.5, color: selected ? tint : scheme.onSurfaceVariant),
              const SizedBox(width: 5),
              Text(
                '${agent.displayName} (:${agent.defaultPort})',
                style: theme.textTheme.labelSmall?.copyWith(
                  color: selected ? (dark ? Color.lerp(tint, Colors.white, 0.22)! : tint) : scheme.onSurface,
                  fontWeight: selected ? FontWeight.w700 : FontWeight.w600,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
