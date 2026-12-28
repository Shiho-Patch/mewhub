import 'dart:async';

import 'package:flutter/foundation.dart';

import '../ai/provider_config.dart';
import '../core/util.dart';
import '../data/database.dart';
import '../data/settings.dart';
import '../state/background_generation.dart';
import 'work_crypto.dart';
import 'work_event_reducer.dart';
import 'work_models.dart';
import 'work_transport.dart';

const Set<String> _kLegacySyntheticUltraAgentIds = {'coordinator', 'researcher', 'planner', 'coder', 'verifier'};

const Set<String> _kLegacySyntheticUltraDescriptions = {
  'scan workspace structure and git state',
  'scan workspace structure, stack markers, and git state',
  'draft structured execution plan',
  'inspect git diff and status on turn completion',
  'inspect git status and diff on turn completion',
  'orchestrating parallel sub-agents',
  'executing primary worker turn',
  'waiting for coder turn completion',
  'workspace scan completed',
  'workspace scan cancelled',
  'scanning repository files',
  'finalizing background scan',
  'synthesizing plan from scan',
  'plan ready',
  'checking git status and diff',
  'verification finished',
  'verification cancelled',
  'skipped due to turn failure',
  'all ultra sub-agents finished',
  'orchestration stopped',
  'code turn completed',
  'code turn failed',
  'running turn',
};

bool _isPrimarySessionAgentRecord(WorkAgentInfo agent) {
  if (agent.parentAgentId.trim().isNotEmpty) return false;
  final id = agent.agentId.trim().toLowerCase();
  return id == 'agent_main' || id == 'primary' || id == 'main';
}

/// Returns true when [agent] represents a genuine sub-agent invoked in
/// [currentSessionId] rather than a primary thread wrapper, a cross-session
/// record, or a legacy persisted synthetic Ultra placeholder.
bool isDisplayableSubagent(WorkAgentInfo agent, {String? currentSessionId}) {
  if (_isPrimarySessionAgentRecord(agent)) return false;
  final sid = currentSessionId?.trim() ?? '';
  final agentSid = agent.sessionId.trim();
  if (sid.isNotEmpty && agentSid.isNotEmpty && agentSid != sid) return false;
  final id = agent.agentId.trim().toLowerCase();
  if (_kLegacySyntheticUltraAgentIds.contains(id)) {
    final summary = agent.taskSummary.trim().toLowerCase();
    final action = agent.currentAction.trim().toLowerCase();
    final prompt = agent.prompt.trim().toLowerCase();
    if (_kLegacySyntheticUltraDescriptions.contains(summary) ||
        _kLegacySyntheticUltraDescriptions.contains(action) ||
        _kLegacySyntheticUltraDescriptions.contains(prompt) ||
        prompt.startsWith('scan workspace structure, stack markers, and git state at ')) {
      return false;
    }
  }
  return true;
}

/// Reactive controller for a single remote Work Mode session.
///
/// Manages SQLite event persistence, deterministic projection through
/// [WorkEventReducer], offline [WorkOutboxItem] queueing with FIFO replay,
/// `usage.metrics` attribution into `usage_stats(source: 'work')`, and
/// mobile background-generation lifetime hooks.
class WorkSessionController extends ChangeNotifier {
  WorkSessionController({
    required this._session,
    required this._db,
    required this._transportProvider,
    this._onSessionChanged,
    this._modelRefNormalizer,
    this._onModelUsed,
  });

  final AppDatabase _db;
  final WorkTransportClient? Function() _transportProvider;
  final void Function(WorkSession updated)? _onSessionChanged;
  final String Function(String ref)? _modelRefNormalizer;
  final void Function(String modelRef)? _onModelUsed;

  WorkSession _session;
  final List<WorkEvent> _events = [];
  final Set<int> _seenSeqs = {};
  final Set<String> _recordedUsageEventIds = {};
  List<WorkOutboxItem> _pendingOutbox = const [];
  List<WorkAgentInfo> _remoteAgents = const [];
  List<WorkDiffFile> _remoteDiffs = const [];
  WorkDiffSummary? _remoteDiffSummary;
  bool _hasRemoteDiffs = false;
  WorkReducedState _state = const WorkReducedState();
  WorkReasoningEffort? _reasoningEffortOverride;
  String? _lastError;
  bool _loaded = false;
  bool _hydratingState = false;
  bool _backgroundActive = false;
  bool _disposed = false;
  bool _flushingOutbox = false;
  Future<int>? _hydrating;

  WorkSession get session => _session;
  List<WorkEvent> get events => List<WorkEvent>.unmodifiable(_events);
  List<WorkOutboxItem> get pendingOutbox => List<WorkOutboxItem>.unmodifiable(_pendingOutbox);
  WorkReducedState get state => _state;
  String? get lastError => _lastError;
  bool get isLoaded => _loaded;
  bool get isHydrating => _hydratingState;

  List<WorkTimelineEntry> get entries => _state.entries;
  List<WorkPlanStep> get planSteps => _state.planSteps;
  List<WorkApprovalRequest> get pendingApprovals => _state.pendingApprovals;
  List<WorkDiffFile> get diffs => _hasRemoteDiffs ? List<WorkDiffFile>.unmodifiable(_remoteDiffs) : _state.diffs;
  List<WorkPreviewPort> get previewPorts => _state.previewPorts;
  List<WorkArtifact> get artifacts => _state.artifacts;
  List<WorkCheckpoint> get checkpoints => _state.checkpoints;
  Map<String, List<WorkAgentLogStep>> get agentLogsById => _state.agentLogsById;
  List<WorkAgentLogStep> agentLogsFor(String agentId) => _state.agentLogsById[agentId] ?? const [];

  List<WorkAgentInfo> get agents {
    final List<WorkAgentInfo> combined;
    if (_remoteAgents.isEmpty) {
      combined = _state.agents;
    } else if (_state.agents.isEmpty) {
      combined = _remoteAgents;
    } else {
      final merged = <String, WorkAgentInfo>{for (final a in _remoteAgents) a.agentId: a};
      for (final a in _state.agents) {
        final prev = merged[a.agentId];
        if (prev == null || a.updatedAtMs >= prev.updatedAtMs) {
          merged[a.agentId] = a;
        }
      }
      combined = merged.values.toList()
        ..sort((a, b) {
          final cmp = a.startedAtMs.compareTo(b.startedAtMs);
          return cmp != 0 ? cmp : a.agentId.compareTo(b.agentId);
        });
    }
    return List<WorkAgentInfo>.unmodifiable(
      combined.where((a) => isDisplayableSubagent(a, currentSessionId: _session.id)),
    );
  }

  int get activeAgentCount {
    final currentAgents = agents;
    if (currentAgents.isNotEmpty) {
      return currentAgents.where((a) => a.isActive).length;
    }
    if (_events.isNotEmpty || _remoteAgents.isNotEmpty) {
      return 0;
    }
    return _session.activeAgentCount;
  }

  int get totalFilesChanged {
    if (_hasRemoteDiffs && _remoteDiffSummary != null) return _remoteDiffSummary!.filesChanged;
    if (_state.diffs.isNotEmpty || _state.totalFilesChanged > 0) return _state.totalFilesChanged;
    return _session.filesChanged;
  }

  int get totalAdditions {
    if (_hasRemoteDiffs && _remoteDiffSummary != null) return _remoteDiffSummary!.additions;
    if (_state.diffs.isNotEmpty || _state.totalAdditions > 0) return _state.totalAdditions;
    return _session.additions;
  }

  int get totalDeletions {
    if (_hasRemoteDiffs && _remoteDiffSummary != null) return _remoteDiffSummary!.deletions;
    if (_state.diffs.isNotEmpty || _state.totalDeletions > 0) return _state.totalDeletions;
    return _session.deletions;
  }

  String get activeReasoningEffort {
    final override = _reasoningEffortOverride;
    if (override != null) return override.wire;
    final raw = _state.activeReasoningEffort.trim();
    if (raw.isNotEmpty) return WorkReasoningEffort.fromWire(raw, _session.reasoningEffort).wire;
    return _session.reasoningEffort.wire;
  }

  WorkSessionState get sessionState => _state.sessionState;
  int get totalInputTokens => _state.totalInputTokens;
  int get totalOutputTokens => _state.totalOutputTokens;
  double get estimatedUsd => _state.estimatedUsd;
  int get lastSeq => _state.lastSeq > _session.lastAckedSeq ? _state.lastSeq : _session.lastAckedSeq;
  String get terminalOutput => _state.terminalOutput;

  bool get isRunning => sessionState.isActive;
  bool get hasPendingApprovals => pendingApprovals.isNotEmpty;
  bool get hasQueuedOffline => _pendingOutbox.isNotEmpty;

  String _normalizeModelRef(String ref) {
    final trimmed = ref.trim();
    if (trimmed.isEmpty) return '';
    return _modelRefNormalizer == null ? trimmed : _modelRefNormalizer(trimmed);
  }

  /// Updates non-cursor session metadata synced from the remote node without
  /// discarding locally reduced timeline state or advancing `lastAckedSeq`.
  void mergeRemoteMetadata(WorkSession remote) {
    if (_disposed || remote.id != _session.id) return;
    final effortOrTierChanged =
        _session.reasoningEffort != remote.reasoningEffort || _session.executionTier != remote.executionTier;
    final nextLastCompletedSeq = remote.lastCompletedSeq > _session.lastCompletedSeq
        ? remote.lastCompletedSeq
        : _session.lastCompletedSeq;
    final nextLastCompletedAtMs = remote.lastCompletedSeq > _session.lastCompletedSeq
        ? remote.lastCompletedAtMs
        : (remote.lastCompletedAtMs > _session.lastCompletedAtMs
              ? remote.lastCompletedAtMs
              : _session.lastCompletedAtMs);
    final nextLastReadSeq = remote.lastReadSeq > _session.lastReadSeq ? remote.lastReadSeq : _session.lastReadSeq;
    final nextLastReadAtMs = remote.lastReadSeq > _session.lastReadSeq
        ? remote.lastReadAtMs
        : (remote.lastReadAtMs > _session.lastReadAtMs ? remote.lastReadAtMs : _session.lastReadAtMs);
    final nextArchived = remote.archived;
    final changed =
        _session.title != remote.title ||
        _session.workspacePath != remote.workspacePath ||
        _session.workspaceName != remote.workspaceName ||
        _session.gitBranch != remote.gitBranch ||
        _session.modelRef != remote.modelRef ||
        _session.approvalPolicy != remote.approvalPolicy ||
        effortOrTierChanged ||
        _session.engineId != remote.engineId ||
        _session.pinned != remote.pinned ||
        _session.lastPreview != remote.lastPreview ||
        _session.activeAgentCount != remote.activeAgentCount ||
        _session.filesChanged != remote.filesChanged ||
        _session.additions != remote.additions ||
        _session.deletions != remote.deletions ||
        _session.lastCompletedSeq != nextLastCompletedSeq ||
        _session.lastCompletedAtMs != nextLastCompletedAtMs ||
        _session.lastReadSeq != nextLastReadSeq ||
        _session.lastReadAtMs != nextLastReadAtMs ||
        _session.archived != nextArchived ||
        (_events.isEmpty && _session.state != remote.state);
    if (effortOrTierChanged) {
      _reasoningEffortOverride = null;
    }
    _session = _session.copyWith(
      workspacePath: remote.workspacePath,
      workspaceName: remote.workspaceName.isNotEmpty ? remote.workspaceName : _session.workspaceName,
      gitBranch: remote.gitBranch,
      title: remote.title,
      modelRef: remote.modelRef,
      approvalPolicy: remote.approvalPolicy,
      reasoningEffort: remote.reasoningEffort,
      executionTier: remote.executionTier,
      engineId: remote.engineId,
      pinned: remote.pinned,
      lastPreview: remote.lastPreview.isNotEmpty ? remote.lastPreview : _session.lastPreview,
      activeAgentCount: _events.isEmpty ? remote.activeAgentCount : _session.activeAgentCount,
      filesChanged: _events.isEmpty ? remote.filesChanged : _session.filesChanged,
      additions: _events.isEmpty ? remote.additions : _session.additions,
      deletions: _events.isEmpty ? remote.deletions : _session.deletions,
      lastCompletedSeq: nextLastCompletedSeq,
      lastCompletedAtMs: nextLastCompletedAtMs,
      lastReadSeq: nextLastReadSeq,
      lastReadAtMs: nextLastReadAtMs,
      archived: nextArchived,
      state: _events.isEmpty ? remote.state : _session.state,
      updatedAt: remote.updatedAt.isAfter(_session.updatedAt) ? remote.updatedAt : _session.updatedAt,
    );
    if (changed) notifyListeners();
  }

  /// Loads persisted events and pending outbox entries from SQLite.
  Future<void> loadFromDb() async {
    final storedEvents = await _db.listWorkEvents(_session.id);
    final storedOutbox = await _db.listWorkOutbox(sessionId: _session.id);
    if (_disposed) return;

    _events
      ..clear()
      ..addAll(storedEvents);
    _seenSeqs
      ..clear()
      ..addAll(storedEvents.map((e) => e.seq));
    for (final ev in storedEvents) {
      if (ev.type == 'usage.metrics' || ev.type == 'cost.metrics') {
        _recordedUsageEventIds.add(ev.eventId);
      }
    }
    _pendingOutbox = storedOutbox;
    _loaded = true;
    _recomputeState();
    notifyListeners();
  }

  /// Applies a live or replayed [WorkEvent] from the remote daemon.
  Future<void> applyIncomingEvent(WorkEvent event) async {
    final applied = await applyBatchEvents([event]);
    if (_disposed || applied == 0) return;
    final transport = _transportProvider();
    if (transport != null && transport.isConnected && event.seq > 0) {
      unawaited(transport.sendAck(_session.id, event.seq));
    }
  }

  /// Inserts unseen [WorkEvent]s in a single SQLite batch, handles
  /// `session.snapshot_reset`, clears echoed outbox items, attributes usage,
  /// recomputes reduced state once, and persists the updated session header.
  Future<int> applyBatchEvents(List<WorkEvent> incoming) async {
    if (_disposed || incoming.isEmpty) return 0;

    final relevant = incoming.where((e) => e.sessionId == _session.id).toList()..sort((a, b) => a.seq.compareTo(b.seq));
    if (relevant.isEmpty) return 0;

    var latestResetIndex = -1;
    for (var i = relevant.length - 1; i >= 0; i--) {
      if (relevant[i].type == 'session.snapshot_reset') {
        latestResetIndex = i;
        break;
      }
    }

    final List<WorkEvent> newEvents;
    List<WorkEvent>? replacedEvents;
    if (latestResetIndex >= 0) {
      final bySeq = <int, WorkEvent>{};
      for (var i = latestResetIndex; i < relevant.length; i++) {
        bySeq[relevant[i].seq] = relevant[i];
      }
      final replaced = bySeq.values.toList()..sort((a, b) => a.seq.compareTo(b.seq));
      _seenSeqs
        ..clear()
        ..addAll(replaced.map((e) => e.seq));
      newEvents = replaced;
      replacedEvents = replaced;
      await _db.replaceWorkEvents(_session.id, replaced);
    } else {
      newEvents = <WorkEvent>[];
      for (final event in relevant) {
        if (_seenSeqs.add(event.seq)) {
          newEvents.add(event);
        }
      }
      if (newEvents.isEmpty) return 0;
      await _db.insertWorkEvents(newEvents);
    }

    if (_disposed) return newEvents.length;

    // Clear confirmed offline outbox items when echoed back by the daemon.
    final echoedIds = <String>{};
    for (final event in newEvents) {
      final echoedClientMsgId = asStrOrNull(event.payload['client_msg_id'] ?? event.payload['clientMsgId']);
      if (echoedClientMsgId != null && echoedClientMsgId.isNotEmpty) {
        echoedIds.add(echoedClientMsgId);
      }
    }
    if (echoedIds.isNotEmpty && _pendingOutbox.isNotEmpty) {
      final matchedIds = _pendingOutbox
          .where((item) => echoedIds.contains(item.clientMsgId))
          .map((item) => item.clientMsgId)
          .toSet();
      if (matchedIds.isNotEmpty) {
        for (final clientMsgId in matchedIds) {
          await _db.deleteWorkOutboxByClientMsgId(clientMsgId);
        }
        _pendingOutbox = _pendingOutbox.where((item) => !matchedIds.contains(item.clientMsgId)).toList();
      }
    }

    // Attribute remote token usage into MewHub's unified usage_stats table with source='work'.
    for (final event in newEvents) {
      if (event.type == 'file.diff_updated' || event.type == 'file.diff' || event.type == 'session.snapshot_reset') {
        _hasRemoteDiffs = false;
      }
      if (event.type == 'turn.started' || event.type == 'session.snapshot_reset') {
        final evEffort = asStr(event.payload['reasoning_effort'] ?? event.payload['reasoningEffort']).trim();
        if (evEffort.isNotEmpty) {
          _reasoningEffortOverride = null;
        }
      }
      if ((event.type == 'usage.metrics' || event.type == 'cost.metrics') &&
          _recordedUsageEventIds.add(event.eventId)) {
        final input = asInt(event.payload['input_tokens'] ?? event.payload['inputTokens'] ?? event.payload['input']);
        final output = asInt(
          event.payload['output_tokens'] ?? event.payload['outputTokens'] ?? event.payload['output'],
        );
        final cached = asInt(
          event.payload['cached_tokens'] ?? event.payload['cachedTokens'] ?? event.payload['cached'],
        );
        if (input > 0 || output > 0 || cached > 0) {
          final modelId = asStr(
            event.payload['model_id'] ?? event.payload['modelId'],
            _session.modelRef.isEmpty ? 'work-remote' : _session.modelRef,
          );
          final modelName = asStr(event.payload['model_name'] ?? event.payload['modelName'], modelId);
          await _db.recordUsage(modelId, modelName, input, output, cached, source: 'work');
        }
      }
    }

    if (_disposed) return newEvents.length;
    if (replacedEvents != null) {
      _events
        ..clear()
        ..addAll(replacedEvents);
    } else {
      _events.addAll(newEvents);
    }
    _recomputeState();

    var maxSeq = _session.lastAckedSeq;
    var maxTsMs = _session.updatedAt.millisecondsSinceEpoch;
    var nextCompletedSeq = _session.lastCompletedSeq;
    var nextCompletedAtMs = _session.lastCompletedAtMs;
    for (final ev in newEvents) {
      if (ev.seq > maxSeq) maxSeq = ev.seq;
      if (ev.tsMs > maxTsMs) maxTsMs = ev.tsMs;
      if ((ev.type == 'turn.completed' || ev.type == 'turn.failed') && ev.seq > nextCompletedSeq) {
        nextCompletedSeq = ev.seq;
        nextCompletedAtMs = ev.tsMs;
      }
    }
    if (_state.lastSeq > maxSeq) maxSeq = _state.lastSeq;

    var latestPreview = _session.lastPreview;
    for (var i = _state.entries.length - 1; i >= 0; i--) {
      final entry = _state.entries[i];
      if (entry is AssistantMessageEntry && entry.text.trim().isNotEmpty) {
        latestPreview = truncate(entry.text.trim().replaceAll(RegExp(r'\s+'), ' '), 120);
        break;
      }
      if (entry is UserPromptEntry && entry.text.trim().isNotEmpty) {
        latestPreview = truncate(entry.text.trim().replaceAll(RegExp(r'\s+'), ' '), 120);
        break;
      }
    }

    _session = _session.copyWith(
      state: _state.sessionState,
      lastAckedSeq: maxSeq,
      unreadApprovals: _state.pendingApprovals.length,
      totalInputTokens: _state.totalInputTokens,
      totalOutputTokens: _state.totalOutputTokens,
      estimatedUsd: _state.estimatedUsd,
      lastPreview: latestPreview,
      activeAgentCount: activeAgentCount,
      filesChanged: totalFilesChanged,
      additions: totalAdditions,
      deletions: totalDeletions,
      lastCompletedSeq: nextCompletedSeq,
      lastCompletedAtMs: nextCompletedAtMs,
      updatedAt: DateTime.fromMillisecondsSinceEpoch(maxTsMs),
    );
    await _db.saveWorkSession(_session);
    _syncBackgroundTask();
    _onSessionChanged?.call(_session);
    notifyListeners();
    return newEvents.length;
  }

  /// Downloads missing session event pages from the remote daemon into SQLite.
  /// Concurrent calls coalesce onto the same in-flight hydration future.
  Future<int> hydrateFromRemote() {
    if (_disposed) return Future<int>.value(0);
    final inflight = _hydrating;
    if (inflight != null) return inflight;
    final future = _hydrateFromRemoteImpl().whenComplete(() => _hydrating = null);
    _hydrating = future;
    return future;
  }

  Future<int> _hydrateFromRemoteImpl() async {
    final transport = _transportProvider();
    if (_disposed || transport == null || !transport.isConnected) return 0;

    _hydratingState = true;
    notifyListeners();
    var totalApplied = 0;
    try {
      var cursor = await _db.maxWorkEventSeq(_session.id);
      const pageSize = 500;
      while (!_disposed && transport.isConnected) {
        final page = await transport.fetchSessionEvents(_session.id, afterSeq: cursor, limit: pageSize);
        if (_disposed || page.events.isEmpty) break;
        final applied = await applyBatchEvents(page.events);
        totalApplied += applied;
        final nextCursor = page.events.fold<int>(cursor, (m, e) => e.seq > m ? e.seq : m);
        if (nextCursor <= cursor) break;
        cursor = nextCursor;
        if (!page.hasMore) break;
      }

      if (!_disposed && totalApplied > 0 && transport.isConnected && cursor > 0) {
        unawaited(transport.sendAck(_session.id, cursor));
      }
      return totalApplied;
    } finally {
      _hydratingState = false;
      if (!_disposed) notifyListeners();
    }
  }

  /// Sends a new user prompt turn, queueing idempotently in SQLite `work_outbox`
  /// with a UUIDv7 `client_msg_id` whenever the node is offline or unreachable.
  Future<void> sendTurn(
    String prompt, {
    List<String> attachments = const [],
    String? modelRef,
    String? reasoningEffort,
    WorkExecutionTier? executionTier,
    WorkApprovalPolicy? approvalPolicy,
  }) async {
    final trimmed = prompt.trim();
    if (trimmed.isEmpty && attachments.isEmpty) return;
    final effectivePrompt = trimmed.isNotEmpty ? trimmed : 'Inspect the attached image(s).';
    _lastError = null;

    final clientMsgId = newUuidV7();
    final effectiveModel = _normalizeModelRef(modelRef ?? _session.modelRef);
    final effectivePolicy = approvalPolicy ?? _session.approvalPolicy;
    final effectiveEffort = (reasoningEffort != null && reasoningEffort.trim().isNotEmpty)
        ? reasoningEffort.trim()
        : _session.reasoningEffort.wire;
    final resolvedEffort = WorkReasoningEffort.fromWire(effectiveEffort, _session.reasoningEffort);
    final effectiveTier = executionTier ?? (resolvedEffort.isUltra ? WorkExecutionTier.ultra : _session.executionTier);
    final params = <String, dynamic>{
      'session_id': _session.id,
      'client_msg_id': clientMsgId,
      'prompt': effectivePrompt,
      if (attachments.isNotEmpty) 'attachments': attachments,
      if (attachments.isNotEmpty) 'images': attachments,
      if (effectiveModel.isNotEmpty) 'model_ref': effectiveModel,
      'reasoning_effort': effectiveEffort,
      'execution_tier': effectiveTier.wire,
      'approval_policy': effectivePolicy.wire,
    };

    if (effectiveModel.isNotEmpty) {
      _onModelUsed?.call(effectiveModel);
    }

    final shouldDeriveTitle = _session.title.trim().isEmpty;
    final shouldBindModel = _session.modelRef.trim().isEmpty && effectiveModel.isNotEmpty;
    if (shouldDeriveTitle || shouldBindModel) {
      final derived = effectivePrompt.replaceAll(RegExp(r'\s+'), ' ');
      _session = _session.copyWith(
        title: shouldDeriveTitle
            ? (derived.length > 48 ? '${derived.substring(0, 48).trimRight()}…' : derived)
            : _session.title,
        modelRef: shouldBindModel ? effectiveModel : _session.modelRef,
        updatedAt: DateTime.now(),
      );
      await _db.saveWorkSession(_session);
      _onSessionChanged?.call(_session);
    }

    await _sendOrEnqueue(kind: 'turn.start', clientMsgId: clientMsgId, params: params);
  }

  /// Sends a mid-turn steering instruction to redirect an active turn.
  Future<void> steerTurn(String instruction) async {
    final trimmed = instruction.trim();
    if (trimmed.isEmpty) return;
    _lastError = null;
    final clientMsgId = newUuidV7();
    await _sendOrEnqueue(
      kind: 'turn.steer',
      clientMsgId: clientMsgId,
      params: {'session_id': _session.id, 'client_msg_id': clientMsgId, 'text': trimmed, 'instruction': trimmed},
    );
  }

  /// Requests graceful interruption of the currently running turn.
  Future<void> interruptTurn() async {
    final transport = _transportProvider();
    if (transport == null) return;
    try {
      await transport.sendRpc('turn.interrupt', {'session_id': _session.id});
    } catch (e) {
      _lastError = e.toString();
      notifyListeners();
    }
  }

  /// Responds to a pending approval request. Enforces the red-team invariant
  /// that L3 critical operations can never be approved via `allow_rule`.
  Future<void> respondApproval(
    String approvalId,
    WorkApprovalDecision decision, {
    String? rulePattern,
    String? feedback,
    Map<String, List<String>>? answers,
  }) async {
    final target = pendingApprovals.where((a) => a.approvalId == approvalId).firstOrNull;
    if (target != null && target.riskLevel == WorkRiskLevel.l3 && decision == WorkApprovalDecision.allowRule) {
      throw ArgumentError('L3 high-risk approvals do not permit allow_rule');
    }

    _lastError = null;
    final clientMsgId = newUuidV7();
    final cleanFeedback = feedback?.trim() ?? '';
    final params = <String, dynamic>{
      'session_id': _session.id,
      'approval_id': approvalId,
      'decision': decision.wire,
      if (rulePattern != null && rulePattern.trim().isNotEmpty) 'rule_pattern': rulePattern.trim(),
      if (cleanFeedback.isNotEmpty) 'steer_text': cleanFeedback,
      if (cleanFeedback.isNotEmpty) 'feedback': cleanFeedback,
      if (answers != null && answers.isNotEmpty) 'answers': answers,
    };
    await _sendOrEnqueue(kind: 'approval.respond', clientMsgId: clientMsgId, params: params);
  }

  /// Triggers the three-level Kill Switch (`soft`, `hard`, or `panic`).
  Future<void> killSwitch({WorkKillSwitchLevel level = WorkKillSwitchLevel.soft}) async {
    final transport = _transportProvider();
    if (transport == null) return;
    await transport.sendRpc('control.kill_switch', {'session_id': _session.id, 'level': level.wire});
  }

  /// Sends input bytes/text to an attached remote PTY terminal.
  Future<void> sendTerminalInput(String ptyId, String data) async {
    final transport = _transportProvider();
    if (transport == null) return;
    await transport.sendRpc('terminal.input', {'session_id': _session.id, 'pty_id': ptyId, 'data': data});
  }

  /// Resizes an attached remote PTY terminal window.
  Future<void> resizeTerminal(String ptyId, int cols, int rows) async {
    final transport = _transportProvider();
    if (transport == null) return;
    await transport.sendRpc('terminal.resize', {
      'session_id': _session.id,
      'pty_id': ptyId,
      'cols': cols,
      'rows': rows,
    });
  }

  /// Updates the session's default approval policy and persists it.
  Future<void> updateApprovalPolicy(WorkApprovalPolicy policy) async {
    _session = _session.copyWith(approvalPolicy: policy, updatedAt: DateTime.now());
    await _db.saveWorkSession(_session);
    _onSessionChanged?.call(_session);
    notifyListeners();
    final transport = _transportProvider();
    if (transport != null && transport.isConnected) {
      unawaited(transport.updateRemoteSession(_session.id, approvalPolicy: policy).catchError((Object _) => null));
    }
  }

  /// Updates the session's reasoning effort (and implied execution tier) and syncs it to the remote node.
  Future<void> updateReasoningEffort(WorkReasoningEffort effort) async {
    final impliedTier = effort.impliedExecutionTier;
    _reasoningEffortOverride = effort;
    _session = _session.copyWith(reasoningEffort: effort, executionTier: impliedTier, updatedAt: DateTime.now());
    await _db.saveWorkSession(_session);
    _onSessionChanged?.call(_session);
    notifyListeners();
    final transport = _transportProvider();
    if (transport != null && transport.isConnected) {
      unawaited(
        transport
            .updateRemoteSession(_session.id, reasoningEffort: effort, executionTier: impliedTier)
            .catchError((Object _) => null),
      );
    }
  }

  /// Updates the session's execution tier (`standard` / `ultra`) and syncs it to the remote node.
  Future<void> updateExecutionTier(WorkExecutionTier tier) async {
    final previousEffort = _session.reasoningEffort;
    final nextEffort = tier == WorkExecutionTier.ultra
        ? WorkReasoningEffort.ultra
        : (previousEffort.isUltra ? WorkReasoningEffort.high : previousEffort);
    if (tier == WorkExecutionTier.ultra || nextEffort != previousEffort) {
      _reasoningEffortOverride = nextEffort;
    }
    _session = _session.copyWith(executionTier: tier, reasoningEffort: nextEffort, updatedAt: DateTime.now());
    await _db.saveWorkSession(_session);
    _onSessionChanged?.call(_session);
    notifyListeners();
    final transport = _transportProvider();
    if (transport != null && transport.isConnected) {
      final syncEffort = tier == WorkExecutionTier.ultra || nextEffort != previousEffort ? nextEffort : null;
      unawaited(
        transport
            .updateRemoteSession(_session.id, executionTier: tier, reasoningEffort: syncEffort)
            .catchError((Object _) => null),
      );
    }
  }

  /// Updates the session's model reference and persists it.
  Future<void> updateModelRef(String modelRef) async {
    final canonical = _normalizeModelRef(modelRef);
    if (canonical.isNotEmpty) {
      _onModelUsed?.call(canonical);
    }
    _session = _session.copyWith(modelRef: canonical, updatedAt: DateTime.now());
    await _db.saveWorkSession(_session);
    _onSessionChanged?.call(_session);
    notifyListeners();
    final transport = _transportProvider();
    if (transport != null && transport.isConnected) {
      unawaited(transport.updateRemoteSession(_session.id, modelRef: canonical).catchError((Object _) => null));
    }
  }

  /// Renames this session locally and persists it.
  Future<void> rename(String title) async {
    final trimmed = title.trim();
    _session = _session.copyWith(title: trimmed, updatedAt: DateTime.now());
    await _db.saveWorkSession(_session);
    _onSessionChanged?.call(_session);
    notifyListeners();
    final transport = _transportProvider();
    if (transport != null && transport.isConnected) {
      unawaited(transport.updateRemoteSession(_session.id, title: trimmed).catchError((Object _) => null));
    }
  }

  /// Refreshes workspace git diffs and summary line totals from the remote node.
  Future<void> refreshDiffs() async {
    final transport = _transportProvider();
    if (_disposed || transport == null || !transport.isConnected) return;
    final wid = _session.workspacePath.isEmpty ? '_none' : _session.workspacePath;
    try {
      final result = await transport.gitDiffSummary(wid);
      if (_disposed) return;
      _remoteDiffs = result.files;
      _remoteDiffSummary = result.summary;
      _hasRemoteDiffs = true;
      _session = _session.copyWith(
        filesChanged: result.summary.filesChanged,
        additions: result.summary.additions,
        deletions: result.summary.deletions,
      );
      await _db.saveWorkSession(_session);
      _onSessionChanged?.call(_session);
      notifyListeners();
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
    }
  }

  /// Refreshes active and historical agent records for this session.
  Future<List<WorkAgentInfo>> refreshAgents() async {
    final transport = _transportProvider();
    if (_disposed || transport == null || !transport.isConnected) return agents;
    try {
      final list = await transport.listAgents(_session.id);
      if (_disposed) return agents;
      _remoteAgents = list;
      _session = _session.copyWith(activeAgentCount: activeAgentCount);
      await _db.saveWorkSession(_session);
      _onSessionChanged?.call(_session);
      notifyListeners();
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
    }
    return agents;
  }

  /// Spawns a helper sub-agent inside this session on the remote node.
  Future<WorkAgentInfo?> spawnAgent({
    required String name,
    required String role,
    required String prompt,
    String? modelRef,
    String? reasoningEffort,
  }) async {
    final transport = _transportProvider();
    if (_disposed || transport == null || !transport.isConnected) return null;
    final created = await transport.spawnAgent(
      _session.id,
      name: name,
      role: role,
      prompt: prompt,
      modelRef: modelRef ?? (_session.modelRef.isEmpty ? null : _session.modelRef),
      reasoningEffort: reasoningEffort ?? _session.reasoningEffort.wire,
    );
    if (_disposed) return created;
    final next = [..._remoteAgents];
    final idx = next.indexWhere((a) => a.agentId == created.agentId);
    if (idx >= 0) {
      next[idx] = created;
    } else {
      next.add(created);
    }
    _remoteAgents = next;
    _session = _session.copyWith(activeAgentCount: activeAgentCount);
    await _db.saveWorkSession(_session);
    _onSessionChanged?.call(_session);
    notifyListeners();
    return created;
  }

  /// Cancels a running sub-agent inside this session.
  Future<void> cancelAgent(String agentId) async {
    final transport = _transportProvider();
    if (_disposed || transport == null || !transport.isConnected) return;
    await transport.cancelAgent(_session.id, agentId);
    if (_disposed) return;
    _remoteAgents = [for (final a in _remoteAgents) a.agentId == agentId ? a.copyWith(status: 'cancelled') : a];
    _session = _session.copyWith(activeAgentCount: activeAgentCount);
    await _db.saveWorkSession(_session);
    _onSessionChanged?.call(_session);
    notifyListeners();
  }

  /// Requests context compaction on the active remote session.
  Future<Map<String, dynamic>> compactContext() async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.compactSession(_session.id);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Launches a structured code review on the active remote session.
  Future<Map<String, dynamic>> startCodeReview({
    String instructions = '',
    String baseBranch = '',
    String commitSha = '',
  }) async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.reviewSession(
        _session.id,
        instructions: instructions,
        baseBranch: baseBranch,
        commitSha: commitSha,
      );
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Uploads an attachment (e.g. image) to the active remote session and returns its server path.
  Future<WorkUploadedAttachment> uploadAttachment({
    required String filename,
    required Uint8List bytes,
    String mimeType = 'application/octet-stream',
  }) async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.uploadSessionAttachment(_session.id, filename: filename, bytes: bytes, mimeType: mimeType);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Reverts the last turn (or before [beforeTurnId]), optionally restoring workspace files from shadow git.
  Future<Map<String, dynamic>> undoLastTurn({String beforeTurnId = '', bool revertFiles = false}) async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.revertSession(_session.id, beforeTurnId: beforeTurnId, revertFiles: revertFiles);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Runs a shell command directly in the session's workspace.
  Future<Map<String, dynamic>> runShellCommand(String command, {int timeoutMs = 60000}) async {
    if (command.trim().isEmpty) return const <String, dynamic>{};
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.runSessionShell(_session.id, command, timeoutMs: timeoutMs);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Fetches live and configured MCP server statuses for this session.
  Future<List<WorkMcpServerStatus>> fetchMcpStatus() async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.fetchSessionMcpStatus(_session.id);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Reloads MCP server configuration on the active session and returns updated statuses.
  Future<List<WorkMcpServerStatus>> reloadMcpServers() async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.reloadSessionMcp(_session.id);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Lists Codex background terminals running for this session.
  Future<List<WorkBackgroundTerminal>> listBackgroundTerminals() async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      return await transport.listBackgroundTerminals(_session.id);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Terminates a specific Codex background terminal by [processId].
  Future<void> terminateBackgroundTerminal(String processId) async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      await transport.terminateBackgroundTerminal(_session.id, processId);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Cleans exited Codex background terminal records for this session.
  Future<void> cleanBackgroundTerminals() async {
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) {
      throw StateError('Not connected to remote Work node');
    }
    _lastError = null;
    try {
      await transport.cleanBackgroundTerminals(_session.id);
    } catch (e) {
      _lastError = e.toString();
      if (!_disposed) notifyListeners();
      rethrow;
    }
  }

  /// Replays all queued offline commands in strict FIFO order once online.
  Future<int> flushOutbox() async {
    if (_disposed || _flushingOutbox) return 0;
    final transport = _transportProvider();
    if (transport == null || !transport.isConnected) return 0;

    _flushingOutbox = true;
    var flushed = 0;
    try {
      final items = await _db.listWorkOutbox(sessionId: _session.id);
      for (final item in items) {
        if (_disposed) break;
        if (!transport.isConnected) break;
        await _db.updateWorkOutboxStatus(item.id, status: 'sending');
        try {
          await transport.sendRpc(item.kind, item.payload, clientMsgId: item.clientMsgId);
          await _db.deleteWorkOutboxItem(item.id);
          flushed++;
        } catch (e) {
          await _db.incrementWorkOutboxRetry(item.id, lastError: e.toString(), status: 'pending');
          _lastError = e.toString();
          break;
        }
      }
      _pendingOutbox = await _db.listWorkOutbox(sessionId: _session.id);
      if (!_disposed) {
        _recomputeState();
        notifyListeners();
      }
    } finally {
      _flushingOutbox = false;
    }
    return flushed;
  }

  /// Removes a queued offline command before it is sent.
  Future<void> cancelQueuedCommand(String clientMsgId) async {
    await _db.deleteWorkOutboxByClientMsgId(clientMsgId);
    _pendingOutbox = _pendingOutbox.where((item) => item.clientMsgId != clientMsgId).toList();
    if (!_disposed) {
      _recomputeState();
      notifyListeners();
    }
  }

  Future<void> _sendOrEnqueue({
    required String kind,
    required String clientMsgId,
    required Map<String, dynamic> params,
  }) async {
    final transport = _transportProvider();
    if (transport != null && transport.isConnected) {
      try {
        await transport.sendRpc(kind, params, clientMsgId: clientMsgId);
        return;
      } catch (e) {
        _lastError = e.toString();
      }
    }

    final item = WorkOutboxItem(
      id: newId(),
      sessionId: _session.id,
      nodeId: _session.nodeId,
      clientMsgId: clientMsgId,
      kind: kind,
      payload: params,
      status: 'pending',
      createdAtMs: DateTime.now().millisecondsSinceEpoch,
    );
    await _db.enqueueWorkOutbox(item);
    _pendingOutbox = await _db.listWorkOutbox(sessionId: _session.id);
    if (!_disposed) {
      _recomputeState();
      notifyListeners();
    }
  }

  void _recomputeState() {
    _state = WorkEventReducer.reduce(_events, pendingOutbox: _pendingOutbox);
  }

  void _syncBackgroundTask() {
    final shouldBeActive = _state.sessionState.isActive;
    if (shouldBeActive && !_backgroundActive) {
      _backgroundActive = true;
      unawaited(BackgroundGeneration.start('work:${_session.id}'));
    } else if (!shouldBeActive && _backgroundActive) {
      _backgroundActive = false;
      unawaited(BackgroundGeneration.stop('work:${_session.id}'));
    }
  }

  @override
  void dispose() {
    _disposed = true;
    if (_backgroundActive) {
      _backgroundActive = false;
      unawaited(BackgroundGeneration.stop('work:${_session.id}'));
    }
    super.dispose();
  }
}

/// Resolves the effective canonical `providerId/modelId` ref for a Work session.
///
/// Priority:
/// 1. Current session model (`controller?.session.modelRef` or `session?.modelRef`),
///    or latest `AssistantMessageEntry` in `controller?.entries` with non-empty `modelId`.
/// 2. Node's remembered `defaultModelRef` (if resolvable in [settings] or when no
///    local chat models exist), else the most recently updated session in
///    [nodeSessions] with a non-empty `modelRef`.
/// 3. Concrete fallback from [settings] (preferring [allowedProviderIds] when
///    non-empty): `lastChatModelId`, `chatModelId`, first enabled chat model,
///    then first chat model overall.
/// 4. Empty string only when zero models exist in [settings].
String resolveEffectiveWorkModelRef(
  AppSettings settings, {
  WorkSessionController? controller,
  WorkSession? session,
  WorkNode? node,
  List<WorkSession> nodeSessions = const [],
  Set<String>? allowedProviderIds,
}) {
  final currentRef = (controller?.session.modelRef ?? '').trim().isNotEmpty
      ? controller!.session.modelRef.trim()
      : (session?.modelRef ?? '').trim();
  if (currentRef.isNotEmpty) {
    return canonicalWorkModelRef(settings, currentRef);
  }

  if (controller != null) {
    final entries = controller.entries;
    for (var i = entries.length - 1; i >= 0; i--) {
      final entry = entries[i];
      if (entry is AssistantMessageEntry) {
        final modelId = entry.modelId?.trim() ?? '';
        if (modelId.isNotEmpty) {
          return canonicalWorkModelRef(settings, modelId);
        }
      }
    }
  }

  final scoped = allowedProviderIds != null && allowedProviderIds.isNotEmpty;
  final allChat = settings.allModels(type: ModelType.chat);
  final allChatIncludingDisabled = settings.allModels(type: ModelType.chat, enabledOnly: false);
  final hasLocalChatModels = allChatIncludingDisabled.isNotEmpty;

  bool refAllowedByScope(String ref) {
    if (!scoped) return true;
    final localId = resolveLocalModelId(settings, ref);
    if (localId != null) {
      final found = settings.findModel(localId);
      return found != null && allowedProviderIds.contains(found.provider.id);
    }
    final slash = ref.indexOf('/');
    if (slash > 0 && slash < ref.length - 1) {
      final prefix = ref.substring(0, slash);
      final isUnimportedLocal = settings.providers.any((p) => p.id == prefix) && !allowedProviderIds.contains(prefix);
      return !isUnimportedLocal;
    }
    return !hasLocalChatModels;
  }

  final nodeRef = node?.defaultModelRef.trim() ?? '';
  if (nodeRef.isNotEmpty &&
      (resolveLocalModelId(settings, nodeRef) != null || !hasLocalChatModels || (scoped && nodeRef.contains('/'))) &&
      refAllowedByScope(nodeRef)) {
    return canonicalWorkModelRef(settings, nodeRef);
  }

  if (nodeSessions.isNotEmpty) {
    final sorted = [...nodeSessions]..sort((a, b) => b.updatedAt.compareTo(a.updatedAt));
    for (final s in sorted) {
      final ref = s.modelRef.trim();
      if (ref.isEmpty) continue;
      final canonical = canonicalWorkModelRef(settings, ref);
      if (canonical.isNotEmpty && (!isUuidLike(canonical) || !hasLocalChatModels) && refAllowedByScope(canonical)) {
        return canonical;
      }
    }
  }

  final candidateLast = settings.findModel(settings.lastChatModelId);
  final candidateDefault = settings.findModel(settings.chatModelId);
  final fallbackModel = scoped
      ? ((candidateLast != null && allowedProviderIds.contains(candidateLast.provider.id) ? candidateLast : null) ??
            (candidateDefault != null && allowedProviderIds.contains(candidateDefault.provider.id)
                ? candidateDefault
                : null) ??
            allChat.where((e) => allowedProviderIds.contains(e.provider.id)).firstOrNull ??
            allChatIncludingDisabled.where((e) => allowedProviderIds.contains(e.provider.id)).firstOrNull ??
            candidateLast ??
            candidateDefault ??
            allChat.firstOrNull ??
            allChatIncludingDisabled.firstOrNull)
      : (candidateLast ?? candidateDefault ?? allChat.firstOrNull ?? allChatIncludingDisabled.firstOrNull);
  if (fallbackModel != null) {
    return canonicalWorkModelRef(settings, fallbackModel.model.id);
  }
  return '';
}
