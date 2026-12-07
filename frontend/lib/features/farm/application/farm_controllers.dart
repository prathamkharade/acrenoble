import 'dart:ui';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/farm_repository.dart';
import '../domain/plot_grid.dart';

/// Farm cards (Farm tab).
class FarmsController extends PagedNotifier<Node> {
  @override
  ListQuery get initialQuery => const ListQuery(sort: 'name');

  @override
  Future<PageData<Node>> fetch(ListQuery query, String? cursor) => ref.read(farmRepositoryProvider).listFarms(query, cursor);

  Future<Node> add(Map<String, dynamic> body) async {
    final n = await ref.read(farmRepositoryProvider).create('farms', body);
    upsertLocal(n, (a, b) => a.id == b.id);
    return n;
  }
}

final farmsProvider = NotifierProvider<FarmsController, PagedState<Node>>(FarmsController.new);

/// Editor state on top of the server layout: edited shapes, undo/redo (RULES §7).
class LayoutState {
  const LayoutState({required this.base, this.edits = const {}, this.undo = const [], this.redo = const []});

  final FarmLayout base;
  final Map<String, List<Offset>> edits; // node id → edited shape
  final List<Map<String, List<Offset>>> undo, redo;

  bool get dirty => edits.isNotEmpty;

  List<Offset>? shapeOf(Node n) => edits[n.id] ?? n.shape;

  LayoutState copyWith({
    FarmLayout? base,
    Map<String, List<Offset>>? edits,
    List<Map<String, List<Offset>>>? undo,
    List<Map<String, List<Offset>>>? redo,
  }) => LayoutState(base: base ?? this.base, edits: edits ?? this.edits, undo: undo ?? this.undo, redo: redo ?? this.redo);
}

class FarmLayoutController extends AsyncNotifier<LayoutState> {
  FarmLayoutController(this.farmId);
  final String farmId;

  FarmRepository get _repo => ref.read(farmRepositoryProvider);

  @override
  Future<LayoutState> build() async => LayoutState(base: await _repo.layout(farmId));

  Future<void> reload() async {
    state = await AsyncValue.guard(build);
  }

  /// Records a shape change (one undo step per gesture: call with [commit] at gesture end).
  void setShape(String id, List<Offset> pts, {bool commit = true}) {
    final s = state.value;
    if (s == null) return;
    state = AsyncData(s.copyWith(edits: {...s.edits, id: pts}, undo: commit ? [...s.undo, s.edits] : null, redo: commit ? const [] : null));
  }

  void beginGesture() {
    final s = state.value;
    if (s != null) state = AsyncData(s.copyWith(undo: [...s.undo, s.edits], redo: const []));
  }

  void undo() {
    final s = state.value;
    if (s == null || s.undo.isEmpty) return;
    state = AsyncData(s.copyWith(edits: s.undo.last, undo: s.undo.sublist(0, s.undo.length - 1), redo: [...s.redo, s.edits]));
  }

  void redo() {
    final s = state.value;
    if (s == null || s.redo.isEmpty) return;
    state = AsyncData(s.copyWith(edits: s.redo.last, redo: s.redo.sublist(0, s.redo.length - 1), undo: [...s.undo, s.edits]));
  }

  void discard() {
    final s = state.value;
    if (s != null) state = AsyncData(LayoutState(base: s.base));
  }

  /// Saves edited shapes as one versioned write. Returns false when the server had a
  /// newer layout: the server copy is shown and the edits are dropped.
  Future<bool> save() async {
    final s = state.value;
    if (s == null || !s.dirty) return true;
    final b = s.base;
    final changed = <({String kind, Node node})>[
      for (final (kind, list) in [('blocks', b.blocks), ('fields', b.fields), ('plots', b.plots), ('features', b.features)])
        for (final n in list)
          if (s.edits.containsKey(n.id)) (kind: kind, node: n.withShape(s.edits[n.id])),
    ];
    try {
      state = AsyncData(LayoutState(base: await _repo.saveLayout(farmId, b.layoutVersion, changed)));
      return true;
    } on LayoutConflict catch (c) {
      state = AsyncData(LayoutState(base: c.current));
      return false;
    }
  }

  Future<Node> add(String table, Map<String, dynamic> body) async {
    final n = await _repo.create(table, body);
    await reload();
    return n;
  }
}

final farmLayoutProvider = AsyncNotifierProvider.family<FarmLayoutController, LayoutState, String>(FarmLayoutController.new);

/// Plot seat-map grid: packed plants + selection + bulk actions.
class GridState {
  GridState(this.grid, {Set<int>? selected, this.queued = 0}) : selected = selected ?? <int>{};
  final PackedGrid grid;
  final Set<int> selected;
  final int queued; // bulk writes waiting for the network
  int tick = 0; // bumps on local mutation so painters repaint
}

class PlotGridController extends AsyncNotifier<GridState?> {
  PlotGridController(this.plotId);
  final String plotId;

  FarmRepository get _repo => ref.read(farmRepositoryProvider);

  @override
  Future<GridState?> build() async {
    final g = await _repo.plants(plotId);
    return g.length == 0 ? null : GridState(g);
  }

  Future<void> reload() async => state = await AsyncValue.guard(build);

  Future<void> generate(Map<String, dynamic> body) async {
    await _repo.generateGrid(plotId, body);
    await reload();
  }

  /// Loads yield / last-activity per plant for the colour modes (online only; the grid keeps the last values).
  Future<void> loadStats() async {
    final s = state.value;
    if (s == null) return;
    s.grid.applyStats(await _repo.plantStats(plotId));
    state = AsyncData(GridState(s.grid, selected: s.selected, queued: s.queued)..tick = s.tick + 1);
  }

  void select(Iterable<int> idx, {bool add = true}) {
    final s = state.value;
    if (s == null) return;
    final next = GridState(s.grid, selected: add ? {...s.selected, ...idx} : idx.toSet(), queued: s.queued);
    state = AsyncData(next);
  }

  void toggle(int i) {
    final s = state.value;
    if (s == null || i < 0) return;
    final sel = {...s.selected};
    if (!sel.remove(i)) sel.add(i);
    state = AsyncData(GridState(s.grid, selected: sel, queued: s.queued));
  }

  void clear() {
    final s = state.value;
    if (s != null) state = AsyncData(GridState(s.grid, queued: s.queued));
  }

  /// Applies [action] to the selection: optimistic locally, sent (or queued offline) via the Outbox.
  Future<bool> bulk(String action, {String? blockedReason, String? varietyId, String? plantedOn}) async {
    final s = state.value;
    if (s == null || s.selected.isEmpty) return true;
    final idx = s.selected.toList()..sort();
    final ids = [for (final i in idx) s.grid.ids[i]];
    s.grid.apply(action, idx, varietyId: varietyId);
    final sent = await _repo.bulk(plotId, ids, action, blockedReason: blockedReason, varietyId: varietyId, plantedOn: plantedOn);
    state = AsyncData(GridState(s.grid, queued: s.queued + (sent ? 0 : 1))..tick = s.tick + 1);
    if (sent && (action == 'replant' || action == 'removed')) await reload(); // new plant ids at the same positions
    return sent;
  }
}

final plotGridProvider = AsyncNotifierProvider.family<PlotGridController, GridState?, String>(PlotGridController.new);
