import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:provider/provider.dart';
import 'package:url_launcher/url_launcher.dart';

import '../ai/factory.dart';
import '../ai/model_registry.dart';
import '../ai/provider_config.dart';
import '../core/i18n.dart';
import '../data/defaults.dart';
import '../data/provider_branding.dart';
import '../state/settings_store.dart';
import '../work/work.dart';
import 'theme.dart';
import 'widgets/common.dart';
import 'widgets/motion.dart';
import 'work/work_ssh_deploy_sheet.dart';

enum _Density { compact, regular, spacious }

_Density _densityFor(double maxHeight) {
  if (maxHeight < 620) return _Density.compact;
  if (maxHeight <= 780) return _Density.regular;
  return _Density.spacious;
}

/// First-run flow: brand identity → cloud agents & open-source ecosystem → ZaKoAPI gateway setup.
class OnboardingPage extends StatefulWidget {
  const OnboardingPage({super.key});

  @override
  State<OnboardingPage> createState() => _OnboardingPageState();
}

class _OnboardingPageState extends State<OnboardingPage> {
  static const _repoUrl = 'https://github.com/mizaawa/mewhub';
  static const _fallbackModels = [
    'gpt-5.1',
    'claude-sonnet-4-5',
    'gemini-2.5-pro',
    'grok-4',
    'deepseek-chat',
    'deepseek-reasoner',
  ];

  final _pages = PageController();
  final _key = TextEditingController();
  int _page = 0;
  bool _hasKey = false;
  bool _busy = false;
  bool _obscureKey = true;

  @override
  void initState() {
    super.initState();
    _key.addListener(_handleKeyChanged);
  }

  @override
  void dispose() {
    _key.removeListener(_handleKeyChanged);
    _pages.dispose();
    _key.dispose();
    super.dispose();
  }

  void _handleKeyChanged() {
    final nextHasKey = _key.text.trim().isNotEmpty;
    if (nextHasKey != _hasKey && mounted) {
      setState(() => _hasKey = nextHasKey);
    }
  }

  void _finish() => context.read<SettingsStore>().update((s) => s.copyWith(onboarded: true));

  void _goToPage(int index) {
    final target = index.clamp(0, 2);
    if (target != 2) FocusScope.of(context).unfocus();
    final duration = MewMotion.duration(context, MewMotion.emphasized);
    if (duration == Duration.zero) {
      _pages.jumpToPage(target);
    } else {
      unawaited(_pages.animateToPage(target, duration: duration, curve: MewMotion.decelerate));
    }
  }

  void _back() {
    if (_page <= 0) return;
    _goToPage(_page - 1);
  }

  Future<void> _openExternal(String rawUrl, {required String errorLabel}) async {
    try {
      final opened = await launchUrl(Uri.parse(rawUrl), mode: LaunchMode.externalApplication);
      if (!opened && mounted) toast(context, errorLabel, error: true);
    } catch (_) {
      if (mounted) toast(context, errorLabel, error: true);
    }
  }

  Future<void> _pasteKey() async {
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final text = data?.text?.trim() ?? '';
    if (!mounted) return;
    if (text.isEmpty) {
      toast(context, t('剪贴板为空', 'Clipboard is empty'));
      return;
    }
    _key.value = TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: text.length),
    );
  }

  Future<void> _activateZako() async {
    final apiKey = _key.text.trim();
    if (apiKey.isEmpty || _busy) return;
    FocusScope.of(context).unfocus();
    setState(() => _busy = true);

    final store = context.read<SettingsStore>();
    final zakoTpl = store.value.providers.firstWhere((p) => p.id == zakoProviderId, orElse: zakoProvider);
    var p = zakoTpl.copyWith(apiKey: apiKey, baseUrl: zakoBaseUrl, enabled: true);

    var usedFallback = false;
    try {
      final remote = await providerFor(p).listModels().timeout(const Duration(seconds: 10));
      final chatLike = remote.where((r) => ModelRegistry.guess(r.id).type == ModelType.chat).take(60).toList();
      if (chatLike.isNotEmpty) {
        final existing = p.models.map((m) => m.modelId).toSet();
        p = p.copyWith(
          models: [
            ...p.models.where((m) => remote.any((r) => r.id == m.modelId) || remote.length < 3),
            for (final r in chatLike)
              if (!existing.contains(r.id)) ModelRegistry.guess(r.id, displayName: r.name),
          ],
        );
      } else {
        usedFallback = true;
      }
    } catch (e) {
      usedFallback = true;
      if (mounted) {
        toast(
          context,
          t('无法拉取在线模型，已载入精选预设：$e', 'Could not fetch live models; loaded curated presets: $e'),
          error: true,
        );
      }
    }

    if (usedFallback) {
      final existing = p.models.map((m) => m.modelId).toSet();
      p = p.copyWith(
        models: [
          ...p.models,
          for (final id in _fallbackModels)
            if (!existing.contains(id)) ModelRegistry.guess(id),
        ],
      );
    }

    store.upsertProvider(p);
    final firstChat = p.models.where((m) => m.type == ModelType.chat).firstOrNull;
    if (firstChat != null) {
      store.update((s) {
        final current = s.chatModelId;
        final exists = current != null && s.providers.any((prov) => prov.models.any((m) => m.id == current));
        return exists ? s : s.copyWith(chatModelId: firstChat.id);
      });
    }

    if (!mounted) return;
    setState(() => _busy = false);
    _finish();
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final reduce = MewMotion.reduceMotion(context);

    return Scaffold(
      body: AmbientBackground(
        intensity: 1.35,
        child: SafeArea(
          child: Column(
            children: [
              SizedBox(
                height: 52,
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  child: Row(
                    children: [
                      AnimatedOpacity(
                        opacity: _page > 0 ? 1 : 0,
                        duration: MewMotion.duration(context, MewMotion.fast),
                        child: IgnorePointer(
                          ignoring: _page == 0,
                          child: MewIconButton(
                            icon: Icons.arrow_back_rounded,
                            onTap: _back,
                            tooltip: t('返回', 'Back'),
                            size: 38,
                            iconSize: 19,
                          ),
                        ),
                      ),
                      const Spacer(),
                      if (_page == 2)
                        TextButton(
                          key: const ValueKey('onboarding-skip-btn'),
                          onPressed: _busy ? null : _finish,
                          style: TextButton.styleFrom(
                            foregroundColor: scheme.onSurfaceVariant,
                            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 8),
                            minimumSize: const Size(0, 36),
                          ),
                          child: Text(t('跳过', 'Skip')),
                        ),
                    ],
                  ),
                ),
              ),
              Expanded(
                child: PageView(
                  controller: _pages,
                  onPageChanged: (i) {
                    if (i != 2) FocusScope.of(context).unfocus();
                    setState(() => _page = i);
                  },
                  children: [_buildBrandPage(context), _buildCapabilitiesPage(context), _buildZakoGatewayPage(context)],
                ),
              ),
              Padding(
                padding: const EdgeInsets.only(top: 8, bottom: 16),
                child: Row(
                  mainAxisAlignment: MainAxisAlignment.center,
                  children: [
                    for (var i = 0; i < 3; i++)
                      AnimatedContainer(
                        duration: reduce ? Duration.zero : MewMotion.standard,
                        curve: MewMotion.decelerate,
                        margin: const EdgeInsets.symmetric(horizontal: 4),
                        width: _page == i ? 24 : 7,
                        height: 7,
                        decoration: BoxDecoration(
                          color: _page == i ? scheme.primary : scheme.outline.withValues(alpha: 0.42),
                          borderRadius: MewRadius.rPill,
                        ),
                      ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _pageFrame(
    BuildContext context, {
    required Widget Function(BuildContext context, _Density density, bool allowScroll, double maxHeight) builder,
  }) {
    return LayoutBuilder(
      builder: (context, constraints) {
        final maxHeight = constraints.maxHeight;
        final density = _densityFor(maxHeight);
        final allowScroll = maxHeight < 430;
        final hPad = density == _Density.compact ? 20.0 : 24.0;
        final vPad = switch (density) {
          _Density.compact => 6.0,
          _Density.regular => 14.0,
          _Density.spacious => 24.0,
        };

        final body = Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 500),
            child: Padding(
              padding: EdgeInsets.symmetric(horizontal: hPad, vertical: vPad),
              child: builder(context, density, allowScroll, maxHeight - vPad * 2),
            ),
          ),
        );

        if (allowScroll) {
          return SingleChildScrollView(physics: const ClampingScrollPhysics(), child: body);
        }
        return body;
      },
    );
  }

  Widget _buildBrandPage(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.resolve(theme);
    final dark = theme.brightness == Brightness.dark;
    final reduce = MewMotion.reduceMotion(context);

    final manifesto = [
      (
        Icons.forum_outlined,
        scheme.primary,
        t('多模态灵动对话', 'Multimodal Fluid Chat'),
        t('流式思考链、消息分支树、联网搜索与绘图渲染', 'Streaming reasoning, branch trees, web search & plots'),
      ),
      (
        Icons.terminal_rounded,
        mew.accentPartner,
        t('云端编程双模切换', 'Dual-Mode Cloud Coding'),
        t('一键切入远端服务器 AI 研发工作区', 'One-tap access to your remote AI coding workspace'),
      ),
      (
        Icons.shield_outlined,
        mew.success,
        t('本机优先隐私主权', 'Local-First Privacy'),
        t('本地 SQLite 存储、系统钥匙串加密与多端同步', 'Local SQLite, system keychain & cross-device sync'),
      ),
    ];

    return _pageFrame(
      context,
      builder: (context, density, allowScroll, innerHeight) {
        final compact = density == _Density.compact;
        final spacious = density == _Density.spacious;
        final showSubCaptions = innerHeight >= 460;
        final iconSize = switch (density) {
          _Density.compact => 56.0,
          _Density.regular => 80.0,
          _Density.spacious => 96.0,
        };
        final pedestalPad = compact ? 5.0 : 7.0;
        final innerPad = compact ? 4.0 : 6.0;
        final rowVPadding = switch (density) {
          _Density.compact => 9.0,
          _Density.regular => 13.0,
          _Density.spacious => 16.0,
        };
        final badgeSize = compact ? 34.0 : 38.0;
        final sectionGap = switch (density) {
          _Density.compact => 14.0,
          _Density.regular => 22.0,
          _Density.spacious => 30.0,
        };

        final heroPedestal = Container(
          padding: EdgeInsets.all(pedestalPad),
          decoration: BoxDecoration(
            color: mew.cardSurface.withValues(alpha: dark ? 0.88 : 0.96),
            borderRadius: BorderRadius.circular(compact ? 22 : 30),
            border: Border.all(color: mew.cardBorder.withValues(alpha: dark ? 0.95 : 0.9), width: 1.0),
            boxShadow: MewShadows.floating(context),
          ),
          child: Container(
            padding: EdgeInsets.all(innerPad),
            decoration: BoxDecoration(
              color: mew.accentSoft.withValues(alpha: dark ? 0.55 : 0.72),
              borderRadius: BorderRadius.circular(compact ? 17 : 23),
              border: Border.all(color: mew.subtleBorder.withValues(alpha: dark ? 0.65 : 0.95), width: 0.85),
            ),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(compact ? 14 : 19),
              child: Image.asset('assets/images/icon.png', width: iconSize, height: iconSize),
            ),
          ),
        );

        final wordmarkStyle = (compact ? theme.textTheme.headlineMedium : theme.textTheme.displaySmall)?.copyWith(
          fontWeight: FontWeight.w800,
          letterSpacing: -1.1,
          color: scheme.onSurface,
        );

        return Column(
          mainAxisSize: allowScroll ? MainAxisSize.min : MainAxisSize.max,
          children: [
            if (!allowScroll) const Spacer(flex: 3),
            if (reduce)
              heroPedestal
            else
              TweenAnimationBuilder<double>(
                tween: Tween(begin: 0, end: 1),
                duration: const Duration(milliseconds: 620),
                curve: MewMotion.spring,
                builder: (context, v, child) => Opacity(
                  opacity: v.clamp(0.0, 1.0),
                  child: Transform.scale(scale: 0.86 + 0.14 * v, child: child),
                ),
                child: heroPedestal,
              ),
            SizedBox(height: compact ? 12 : (spacious ? 22 : 18)),
            EntranceFx(index: 1, child: Text('MewHub', style: wordmarkStyle)),
            SizedBox(height: compact ? 4 : 6),
            EntranceFx(
              index: 2,
              child: Text(
                t('全平台 AI 对话与云端编程工作台', 'All-Platform AI Chat & Cloud Coding Studio'),
                textAlign: TextAlign.center,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: (compact ? theme.textTheme.bodyMedium : theme.textTheme.titleMedium)?.copyWith(
                  color: scheme.onSurfaceVariant,
                  fontWeight: FontWeight.w500,
                  height: 1.35,
                ),
              ),
            ),
            if (!compact) ...[
              const SizedBox(height: 12),
              EntranceFx(
                index: 2,
                child: Container(
                  width: 30,
                  height: 2.5,
                  decoration: BoxDecoration(
                    color: scheme.primary.withValues(alpha: 0.42),
                    borderRadius: MewRadius.rPill,
                  ),
                ),
              ),
            ],
            SizedBox(height: sectionGap),
            EntranceFx(
              index: 3,
              child: MewCard(
                borderRadius: MewRadius.rXl,
                padding: EdgeInsets.symmetric(vertical: compact ? 4 : 6),
                child: Column(
                  children: [
                    for (var i = 0; i < manifesto.length; i++) ...[
                      Padding(
                        padding: EdgeInsets.symmetric(horizontal: compact ? 14 : 18, vertical: rowVPadding),
                        child: Row(
                          children: [
                            IconBadge(
                              manifesto[i].$1,
                              color: manifesto[i].$2,
                              size: badgeSize,
                              iconSize: compact ? 17 : 19,
                            ),
                            SizedBox(width: compact ? 12 : 14),
                            Expanded(
                              child: Column(
                                crossAxisAlignment: CrossAxisAlignment.start,
                                children: [
                                  Text(
                                    manifesto[i].$3,
                                    maxLines: 1,
                                    overflow: TextOverflow.ellipsis,
                                    style: theme.textTheme.titleSmall?.copyWith(
                                      color: scheme.onSurface,
                                      fontWeight: FontWeight.w700,
                                      letterSpacing: -0.15,
                                    ),
                                  ),
                                  if (showSubCaptions) ...[
                                    const SizedBox(height: 2),
                                    Text(
                                      manifesto[i].$4,
                                      maxLines: compact ? 1 : 2,
                                      overflow: TextOverflow.ellipsis,
                                      style: theme.textTheme.bodySmall?.copyWith(
                                        color: scheme.onSurfaceVariant,
                                        height: 1.3,
                                      ),
                                    ),
                                  ],
                                ],
                              ),
                            ),
                          ],
                        ),
                      ),
                      if (i < manifesto.length - 1)
                        Divider(
                          indent: compact ? 60 : 70,
                          endIndent: compact ? 14 : 18,
                          height: 1,
                          color: mew.subtleBorder,
                        ),
                    ],
                  ],
                ),
              ),
            ),
            if (allowScroll) SizedBox(height: sectionGap) else const Spacer(flex: 4),
            EntranceFx(
              index: 4,
              child: SizedBox(
                width: double.infinity,
                child: FilledButton(
                  key: const ValueKey('onboarding-next-0'),
                  onPressed: () => _goToPage(1),
                  child: Row(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      Flexible(
                        child: Text(t('探索核心特性', 'Explore Features'), maxLines: 1, overflow: TextOverflow.ellipsis),
                      ),
                      const SizedBox(width: 6),
                      const Icon(Icons.arrow_forward_rounded, size: 18),
                    ],
                  ),
                ),
              ),
            ),
          ],
        );
      },
    );
  }

  Widget _buildCapabilitiesPage(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.resolve(theme);
    final dark = theme.brightness == Brightness.dark;

    final agents = [
      (WorkDeployAgent.codex, 'Codex CLI', ':8443'),
      (WorkDeployAgent.claude, 'Claude Code', ':8445'),
      (WorkDeployAgent.opencode, 'OpenCode', ':8447'),
    ];

    final highlights = [
      t('SSH 一键部署服务端', 'One-click SSH deploy'),
      t('X25519 端到端加密传输', 'X25519 E2EE transport'),
      t('实时项目变更 Diff 审阅', 'Live Diff review'),
      t('L0–L3 安全审批与多智能体 Ultra 协作', 'L0–L3 approvals & Ultra swarm'),
    ];

    final githubTint = workDeployAgentColor(context, WorkDeployAgent.codex);
    final capabilities = [
      (
        Icons.account_tree_outlined,
        scheme.primary,
        t('全协议对话树', 'All-Protocol Threads'),
        t('Responses / Claude / Gemini · 消息分支与收藏', 'Responses / Claude / Gemini · Branch & star'),
      ),
      (
        Icons.extension_outlined,
        mew.accentPartner,
        t('MCP 与工具链', 'MCP & Toolchain'),
        t('远程 MCP 扩展 · 实时搜索 · 函数/空间绘图', 'Remote MCP · Search · Function & 3D plots'),
      ),
      (
        Icons.merge_type_rounded,
        githubTint,
        t('GitHub 深度协同', 'GitHub Integration'),
        t('远端仓库克隆 · 分支管理 · 一键创建 PR', 'Clone repos · Branches · One-tap PRs'),
      ),
      (
        Icons.cloud_done_outlined,
        mew.success,
        t('全平台云同步', 'Cross-Platform Sync'),
        t('Android / iOS / 桌面端 · WebDAV 选择性备份', 'Android / iOS / Desktop · WebDAV backup'),
      ),
    ];

    return _pageFrame(
      context,
      builder: (context, density, allowScroll, innerHeight) {
        final compact = density == _Density.compact;
        final spacious = density == _Density.spacious;
        final gap = switch (density) {
          _Density.compact => 10.0,
          _Density.regular => 14.0,
          _Density.spacious => 18.0,
        };
        final gridGap = compact ? 8.0 : 10.0;
        final tilePad = EdgeInsets.symmetric(horizontal: compact ? 10 : 13, vertical: compact ? 9 : 12);

        Widget capabilityTile((IconData, Color, String, String) item) {
          return Container(
            padding: tilePad,
            decoration: BoxDecoration(
              color: mew.cardSurface,
              borderRadius: compact ? MewRadius.rSm : MewRadius.rMd,
              border: Border.all(color: mew.cardBorder.withValues(alpha: dark ? 0.85 : 0.9), width: 0.85),
              boxShadow: dark ? null : MewShadows.soft(context),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Icon(
                      item.$1,
                      size: compact ? 15 : 17,
                      color: dark ? Color.lerp(item.$2, Colors.white, 0.2)! : item.$2,
                    ),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        item.$3,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: (compact ? theme.textTheme.labelMedium : theme.textTheme.titleSmall)?.copyWith(
                          fontWeight: FontWeight.w700,
                          color: scheme.onSurface,
                          letterSpacing: -0.15,
                        ),
                      ),
                    ),
                  ],
                ),
                SizedBox(height: compact ? 3 : 5),
                Text(
                  item.$4,
                  maxLines: compact ? 1 : 2,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.labelSmall?.copyWith(
                    color: scheme.onSurfaceVariant,
                    fontWeight: FontWeight.w400,
                    height: 1.32,
                  ),
                ),
              ],
            ),
          );
        }

        final heroCard = MewCard(
          borderRadius: compact ? MewRadius.rLg : MewRadius.rXl,
          color: Color.alphaBlend(scheme.primary.withValues(alpha: dark ? 0.08 : 0.035), mew.elevatedSurface),
          borderColor: scheme.primary.withValues(alpha: dark ? 0.28 : 0.20),
          padding: EdgeInsets.all(compact ? 12 : (spacious ? 18 : 15)),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      t('云端三大编程引擎', 'Cloud Coding Agents'),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: (compact ? theme.textTheme.titleSmall : theme.textTheme.titleMedium)?.copyWith(
                        fontWeight: FontWeight.w800,
                        letterSpacing: -0.25,
                        color: scheme.onSurface,
                      ),
                    ),
                  ),
                  const SizedBox(width: 8),
                  MewPillBadge(
                    label: t('双模协同', 'SSH + E2EE'),
                    icon: Icons.verified_user_outlined,
                    color: scheme.primary,
                    compact: true,
                  ),
                ],
              ),
              SizedBox(height: compact ? 8 : 12),
              Row(
                children: [
                  for (var i = 0; i < agents.length; i++) ...[
                    if (i > 0) SizedBox(width: compact ? 6 : 8),
                    Expanded(
                      child: Builder(
                        builder: (context) {
                          final agent = agents[i].$1;
                          final color = workDeployAgentColor(context, agent);
                          return Container(
                            padding: EdgeInsets.symmetric(horizontal: compact ? 6 : 8, vertical: compact ? 7 : 10),
                            decoration: BoxDecoration(
                              color: color.withValues(alpha: dark ? 0.14 : 0.075),
                              borderRadius: MewRadius.rXs,
                              border: Border.all(color: color.withValues(alpha: dark ? 0.30 : 0.20), width: 0.8),
                            ),
                            child: Column(
                              children: [
                                Icon(workDeployAgentIcon(agent), size: compact ? 16 : 19, color: color),
                                SizedBox(height: compact ? 3 : 5),
                                Text(
                                  agents[i].$2,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: theme.textTheme.labelSmall?.copyWith(
                                    color: scheme.onSurface,
                                    fontWeight: FontWeight.w700,
                                    letterSpacing: -0.1,
                                  ),
                                ),
                                const SizedBox(height: 1),
                                Text(
                                  agents[i].$3,
                                  maxLines: 1,
                                  style: theme.textTheme.labelSmall?.copyWith(
                                    color: color,
                                    fontSize: 10.5,
                                    fontWeight: FontWeight.w600,
                                    fontFeatures: const [FontFeature.tabularFigures()],
                                  ),
                                ),
                              ],
                            ),
                          );
                        },
                      ),
                    ),
                  ],
                ],
              ),
              SizedBox(height: compact ? 8 : 12),
              Divider(height: 1, color: mew.subtleBorder),
              SizedBox(height: compact ? 7 : 10),
              if (compact)
                Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      '${highlights[0]} · ${highlights[1]}',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.labelSmall?.copyWith(color: scheme.onSurfaceVariant, height: 1.35),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      '${highlights[2]} · ${highlights[3]}',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.labelSmall?.copyWith(color: scheme.onSurfaceVariant, height: 1.35),
                    ),
                  ],
                )
              else
                Column(
                  children: [
                    for (var i = 0; i < highlights.length; i++) ...[
                      if (i > 0) SizedBox(height: spacious ? 6 : 4),
                      Row(
                        children: [
                          Container(
                            width: 4.5,
                            height: 4.5,
                            decoration: BoxDecoration(
                              color: scheme.primary.withValues(alpha: 0.7),
                              shape: BoxShape.circle,
                            ),
                          ),
                          const SizedBox(width: 8),
                          Expanded(
                            child: Text(
                              highlights[i],
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant, height: 1.3),
                            ),
                          ),
                        ],
                      ),
                    ],
                  ],
                ),
            ],
          ),
        );

        final repoBadgeBg = dark ? const Color(0xFFE6EDF3) : const Color(0xFF24292F);
        final repoBadgeFg = dark ? const Color(0xFF1C2128) : Colors.white;
        final repoCard = MewCard(
          key: const ValueKey('onboarding-repo-card'),
          borderRadius: compact ? MewRadius.rSm : MewRadius.rMd,
          padding: EdgeInsets.symmetric(horizontal: compact ? 12 : 15, vertical: compact ? 9 : 12),
          onTap: () => _openExternal(_repoUrl, errorLabel: t('无法打开 GitHub 仓库', 'Could not open the GitHub repository')),
          child: Row(
            children: [
              Container(
                width: compact ? 32 : 36,
                height: compact ? 32 : 36,
                decoration: BoxDecoration(color: repoBadgeBg, borderRadius: MewRadius.rPill),
                child: Icon(Icons.code_rounded, size: compact ? 17 : 19, color: repoBadgeFg),
              ),
              SizedBox(width: compact ? 10 : 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      'mizaawa/mewhub',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.titleSmall?.copyWith(
                        fontWeight: FontWeight.w700,
                        letterSpacing: -0.2,
                        color: scheme.onSurface,
                      ),
                    ),
                    Text(
                      t('开源仓库 · Star & Releases', 'Open-Source Repo · github.com/mizaawa/mewhub'),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.labelSmall?.copyWith(
                        color: scheme.onSurfaceVariant,
                        fontWeight: FontWeight.w400,
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(width: 8),
              Icon(Icons.open_in_new_rounded, size: compact ? 16 : 18, color: scheme.onSurfaceVariant),
            ],
          ),
        );

        return Column(
          mainAxisSize: allowScroll ? MainAxisSize.min : MainAxisSize.max,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            EntranceFx(
              child: Text(
                t('从灵感到工程交付', 'From Spark to Shipped Code'),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: (compact ? theme.textTheme.titleLarge : theme.textTheme.headlineSmall)?.copyWith(
                  fontWeight: FontWeight.w800,
                  letterSpacing: -0.5,
                  color: scheme.onSurface,
                ),
              ),
            ),
            SizedBox(height: compact ? 2 : 5),
            EntranceFx(
              index: 1,
              child: Text(
                t('内置远端 AI 编程工作模式与全栈扩展生态', 'Remote AI coding agents & full-stack extensible workspace'),
                maxLines: compact ? 1 : 2,
                overflow: TextOverflow.ellipsis,
                style: (compact ? theme.textTheme.bodySmall : theme.textTheme.bodyMedium)?.copyWith(
                  color: scheme.onSurfaceVariant,
                  height: 1.35,
                ),
              ),
            ),
            if (!allowScroll) const Spacer(flex: 2),
            SizedBox(height: gap),
            EntranceFx(index: 2, child: heroCard),
            SizedBox(height: gap),
            EntranceFx(
              index: 3,
              child: Column(
                children: [
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: capabilityTile(capabilities[0])),
                      SizedBox(width: gridGap),
                      Expanded(child: capabilityTile(capabilities[1])),
                    ],
                  ),
                  SizedBox(height: gridGap),
                  Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: capabilityTile(capabilities[2])),
                      SizedBox(width: gridGap),
                      Expanded(child: capabilityTile(capabilities[3])),
                    ],
                  ),
                ],
              ),
            ),
            SizedBox(height: gap),
            EntranceFx(index: 4, child: repoCard),
            if (allowScroll) SizedBox(height: gap + 4) else const Spacer(flex: 3),
            EntranceFx(
              index: 5,
              child: SizedBox(
                width: double.infinity,
                child: FilledButton(
                  key: const ValueKey('onboarding-next-1'),
                  onPressed: () => _goToPage(2),
                  child: Row(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      Flexible(
                        child: Text(
                          t('下一步 · 接入模型服务', 'Next · Connect Model Gateway'),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                      ),
                      const SizedBox(width: 6),
                      const Icon(Icons.arrow_forward_rounded, size: 18),
                    ],
                  ),
                ),
              ),
            ),
          ],
        );
      },
    );
  }

  Widget _buildZakoGatewayPage(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final mew = MewThemeColors.resolve(theme);
    final dark = theme.brightness == Brightness.dark;

    const modelFamilies = [
      ('assets/providers/openai.png', 'ChatGPT'),
      ('assets/providers/anthropic.png', 'Claude'),
      ('assets/providers/xai.png', 'Grok'),
      ('assets/providers/gemini.png', 'Gemini'),
      ('assets/providers/deepseek.png', 'DeepSeek'),
    ];

    return _pageFrame(
      context,
      builder: (context, density, allowScroll, innerHeight) {
        final compact = density == _Density.compact;
        final spacious = density == _Density.spacious;
        final logoSize = compact ? 40.0 : 48.0;
        final gap = switch (density) {
          _Density.compact => 10.0,
          _Density.regular => 14.0,
          _Density.spacious => 18.0,
        };
        final showSecurityNote = innerHeight >= 480;
        final zakoAccent = dark ? const Color(0xFFD6A07F) : const Color(0xFF9C6241);

        final brandCard = Container(
          decoration: BoxDecoration(
            gradient: LinearGradient(
              begin: Alignment.topLeft,
              end: Alignment.bottomRight,
              colors: [
                mew.elevatedSurface,
                Color.alphaBlend(zakoAccent.withValues(alpha: dark ? 0.14 : 0.085), mew.cardSurface),
              ],
            ),
            borderRadius: compact ? MewRadius.rLg : MewRadius.rXl,
            border: Border.all(color: zakoAccent.withValues(alpha: dark ? 0.34 : 0.24), width: 0.95),
            boxShadow: dark ? null : MewShadows.soft(context),
          ),
          padding: EdgeInsets.all(compact ? 12 : (spacious ? 20 : 16)),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Container(
                    width: logoSize,
                    height: logoSize,
                    decoration: BoxDecoration(
                      borderRadius: BorderRadius.circular(compact ? 12 : 14),
                      border: Border.all(color: zakoAccent.withValues(alpha: 0.28), width: 0.9),
                      boxShadow: [
                        BoxShadow(
                          color: mew.shadowColor.withValues(alpha: dark ? 0.32 : 0.12),
                          blurRadius: 10,
                          offset: const Offset(0, 3),
                        ),
                      ],
                    ),
                    child: ClipRRect(
                      borderRadius: BorderRadius.circular(compact ? 11 : 13),
                      child: Image.asset('assets/providers/zako.png', fit: BoxFit.cover),
                    ),
                  ),
                  SizedBox(width: compact ? 10 : 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          'ZaKoAPI',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: (compact ? theme.textTheme.titleMedium : theme.textTheme.titleLarge)?.copyWith(
                            fontWeight: FontWeight.w800,
                            letterSpacing: -0.4,
                            color: scheme.onSurface,
                          ),
                        ),
                        Text(
                          zakoWebsiteHost,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: theme.textTheme.labelSmall?.copyWith(
                            color: scheme.onSurfaceVariant,
                            fontWeight: FontWeight.w500,
                          ),
                        ),
                      ],
                    ),
                  ),
                  const SizedBox(width: 6),
                  MewPillBadge(
                    label: t('官方推荐网关', 'OFFICIAL PARTNER'),
                    icon: Icons.verified_rounded,
                    color: zakoAccent,
                    compact: true,
                  ),
                ],
              ),
              SizedBox(height: compact ? 10 : 14),
              Text(
                t('一把密钥，直连全球旗舰大模型', 'One Key, All Flagship AI Models'),
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: (compact ? theme.textTheme.titleSmall : theme.textTheme.titleMedium)?.copyWith(
                  fontWeight: FontWeight.w800,
                  letterSpacing: -0.25,
                  color: scheme.onSurface,
                  height: 1.28,
                ),
              ),
              SizedBox(height: compact ? 4 : 6),
              Text(
                t(
                  '告别多重月费订阅，按量计费、多号池高并发自动容灾。原生驱动 MewHub 对话与云端 Codex / Claude Code / OpenCode。',
                  'Skip multiple monthly subscriptions. Pay-as-you-go with multi-pool auto-failover across chat & cloud coding agents.',
                ),
                maxLines: compact ? 2 : 4,
                overflow: TextOverflow.ellipsis,
                style: (compact ? theme.textTheme.labelSmall : theme.textTheme.bodySmall)?.copyWith(
                  color: scheme.onSurfaceVariant,
                  height: 1.4,
                  fontWeight: FontWeight.w400,
                ),
              ),
              SizedBox(height: compact ? 9 : 13),
              Wrap(
                spacing: compact ? 5 : 7,
                runSpacing: compact ? 5 : 7,
                children: [
                  for (final family in modelFamilies)
                    Container(
                      padding: EdgeInsets.symmetric(horizontal: compact ? 7 : 8.5, vertical: compact ? 3.5 : 4.5),
                      decoration: BoxDecoration(
                        color: mew.cardSurface.withValues(alpha: dark ? 0.78 : 0.92),
                        borderRadius: MewRadius.rPill,
                        border: Border.all(color: mew.cardBorder.withValues(alpha: 0.9), width: 0.75),
                      ),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          ClipOval(
                            child: Image.asset(family.$1, width: compact ? 14 : 15, height: compact ? 14 : 15),
                          ),
                          const SizedBox(width: 5),
                          Text(
                            family.$2,
                            style: theme.textTheme.labelSmall?.copyWith(
                              color: scheme.onSurface,
                              fontWeight: FontWeight.w600,
                              height: 1.1,
                            ),
                          ),
                        ],
                      ),
                    ),
                  Container(
                    padding: EdgeInsets.symmetric(horizontal: compact ? 7 : 8.5, vertical: compact ? 3.5 : 4.5),
                    decoration: BoxDecoration(
                      color: mew.accentSoft.withValues(alpha: dark ? 0.6 : 0.8),
                      borderRadius: MewRadius.rPill,
                      border: Border.all(color: mew.subtleBorder, width: 0.75),
                    ),
                    child: Text(
                      'Kimi / GLM / MiniMax',
                      style: theme.textTheme.labelSmall?.copyWith(
                        color: scheme.onSurfaceVariant,
                        fontWeight: FontWeight.w600,
                        height: 1.1,
                      ),
                    ),
                  ),
                ],
              ),
              SizedBox(height: compact ? 9 : 13),
              Container(
                width: double.infinity,
                padding: EdgeInsets.symmetric(horizontal: compact ? 10 : 12, vertical: compact ? 6 : 8),
                decoration: BoxDecoration(
                  color: mew.codeSurface.withValues(alpha: dark ? 0.72 : 0.9),
                  borderRadius: MewRadius.rXs,
                  border: Border.all(color: mew.subtleBorder, width: 0.8),
                ),
                child: Row(
                  children: [
                    Icon(Icons.link_rounded, size: 14, color: scheme.onSurfaceVariant),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        t('接入端点 · $zakoBaseUrl', 'Endpoint · $zakoBaseUrl'),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.labelSmall?.copyWith(
                          color: scheme.onSurfaceVariant,
                          fontWeight: FontWeight.w500,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ],
          ),
        );

        final keyField = TextField(
          key: const ValueKey('onboarding-zako-key-field'),
          controller: _key,
          autofocus: false,
          obscureText: _obscureKey,
          autocorrect: false,
          enableSuggestions: false,
          onChanged: (_) => _handleKeyChanged(),
          decoration: InputDecoration(
            labelText: 'API Key',
            hintText: t('粘贴 ZaKoAPI 密钥 (sk-...)', 'Paste your ZaKoAPI key (sk-...)'),
            contentPadding: EdgeInsets.symmetric(horizontal: 16, vertical: compact ? 11 : 14),
            suffixIcon: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                IconButton(
                  key: const ValueKey('onboarding-paste-key-btn'),
                  tooltip: t('粘贴密钥', 'Paste key'),
                  visualDensity: VisualDensity.compact,
                  onPressed: _busy ? null : _pasteKey,
                  icon: const Icon(Icons.content_paste_rounded, size: 18),
                ),
                IconButton(
                  tooltip: _obscureKey ? t('显示 API Key', 'Show API key') : t('隐藏 API Key', 'Hide API key'),
                  visualDensity: VisualDensity.compact,
                  onPressed: () => setState(() => _obscureKey = !_obscureKey),
                  icon: Icon(_obscureKey ? Icons.visibility_outlined : Icons.visibility_off_outlined, size: 18),
                ),
                const SizedBox(width: 4),
              ],
            ),
          ),
        );

        final startEnabled = _hasKey && !_busy;

        return Column(
          mainAxisSize: allowScroll ? MainAxisSize.min : MainAxisSize.max,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (!allowScroll) const Spacer(flex: 2),
            EntranceFx(child: brandCard),
            SizedBox(height: gap),
            EntranceFx(index: 1, child: keyField),
            if (showSecurityNote) ...[
              SizedBox(height: compact ? 6 : 8),
              EntranceFx(
                index: 2,
                child: Row(
                  children: [
                    Icon(Icons.lock_outline_rounded, size: 13.5, color: scheme.onSurfaceVariant),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        t(
                          '密钥加密保存在系统钥匙串中，仅发送至 $zakoBaseUrl。',
                          'Stored encrypted in your system keychain and sent only to $zakoBaseUrl.',
                        ),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.labelSmall?.copyWith(
                          color: scheme.onSurfaceVariant,
                          fontWeight: FontWeight.w400,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ],
            if (allowScroll) SizedBox(height: gap + 4) else const Spacer(flex: 3),
            EntranceFx(
              index: 3,
              child: SizedBox(
                width: double.infinity,
                child: FilledButton(
                  key: const ValueKey('onboarding-start-btn'),
                  onPressed: startEnabled ? _activateZako : null,
                  child: MewAnimatedSwitcher(
                    duration: MewMotion.fast,
                    child: _busy
                        ? SizedBox(
                            key: const ValueKey('busy'),
                            width: 20,
                            height: 20,
                            child: CircularProgressIndicator(strokeWidth: 2, color: scheme.onPrimary),
                          )
                        : Text(t('开始使用', 'Start Using MewHub'), key: const ValueKey('idle')),
                  ),
                ),
              ),
            ),
            SizedBox(height: compact ? 2 : 6),
            EntranceFx(
              index: 4,
              child: TextButton(
                key: const ValueKey('onboarding-zako-site-btn'),
                onPressed: () =>
                    _openExternal(zakoWebsite, errorLabel: t('无法打开 ZaKoAPI 官网', 'Could not open ZaKoAPI website')),
                style: TextButton.styleFrom(
                  foregroundColor: zakoAccent,
                  padding: EdgeInsets.symmetric(horizontal: 10, vertical: compact ? 6 : 8),
                  minimumSize: Size(0, compact ? 34 : 38),
                ),
                child: Text(
                  t('还没有 API Key？前往 ZaKoAPI 官网获取 (zakoapi.ai) ↗', 'No API key yet? Get one at ZaKoAPI (zakoapi.ai) ↗'),
                  textAlign: TextAlign.center,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: theme.textTheme.labelMedium?.copyWith(color: zakoAccent, fontWeight: FontWeight.w600),
                ),
              ),
            ),
          ],
        );
      },
    );
  }
}
