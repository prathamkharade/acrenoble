import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/format/area_units.dart';
import '../../../core/format/org_format.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../application/farm_controllers.dart';
import '../data/farm_repository.dart';
import '../domain/treemap.dart';
import 'plot_grid_page.dart';

/// A shape placed on the schematic canvas: drawn by the owner, or auto-laid out
/// as a treemap by area when nothing is drawn (RULES §7).
class Placed {
  Placed(this.kind, this.node, this.pts, {this.auto = false});
  final String kind; // blocks | fields | plots | features
  final Node node;
  final List<Offset> pts;
  final bool auto;
}

/// Resolves every visible shape at the current drill level. Children without a
/// drawn shape are laid out inside their parent's bounds.
List<Placed> placeShapes(LayoutState s, {String? blockId, String? fieldId}) {
  final b = s.base;
  final canvas = Offset.zero & b.canvas;
  final out = <Placed>[];
  Rect boundsOf(Node n, Rect parentRect, List<Node> siblings) {
    final own = s.shapeOf(n);
    if (own != null) return polyBounds(own);
    final undrawn = siblings.where((x) => s.shapeOf(x) == null).toList();
    final rects = squarify(
      [for (final x in undrawn) x.areaM2 ?? 0],
      parentRect.deflate(parentRect.shortestSide * 0.02),
      gap: parentRect.shortestSide * 0.01,
    );
    return rects[undrawn.indexOf(n)];
  }

  List<Offset> pts(Node n, Rect r) => s.shapeOf(n) ?? rectPoly(r);
  if (blockId == null) {
    for (final n in b.blocks) {
      out.add(Placed('blocks', n, pts(n, boundsOf(n, canvas, b.blocks)), auto: s.shapeOf(n) == null));
    }
  } else {
    final block = b.blocks.firstWhere((x) => x.id == blockId);
    final blockRect = boundsOf(block, canvas, b.blocks);
    final fields = b.fields.where((f) => f.blockId == blockId).toList();
    if (fieldId == null) {
      for (final n in fields) {
        out.add(Placed('fields', n, pts(n, boundsOf(n, blockRect, fields)), auto: s.shapeOf(n) == null));
      }
    } else {
      final field = fields.firstWhere((x) => x.id == fieldId);
      final fieldRect = boundsOf(field, blockRect, fields);
      final plots = b.plots.where((p) => p.fieldId == fieldId).toList();
      for (final n in plots) {
        out.add(Placed('plots', n, pts(n, boundsOf(n, fieldRect, plots)), auto: s.shapeOf(n) == null));
      }
    }
  }
  for (final f in b.features) {
    final p = s.shapeOf(f);
    final here = blockId == null || f.blockId == blockId || (f.blockId == null && fieldId == null);
    if (p != null && here) out.add(Placed('features', f, p));
  }
  return out;
}

class FarmMapPage extends ConsumerStatefulWidget {
  const FarmMapPage({super.key, required this.farmId});
  final String farmId;
  @override
  ConsumerState<FarmMapPage> createState() => _FarmMapPageState();
}

class _FarmMapPageState extends ConsumerState<FarmMapPage> {
  String? _block, _field;
  bool _edit = false;
  String? _selected; // node id being edited
  int? _vertex;
  Offset? _last;
  _Tool _tool = _Tool.move;
  List<Offset>? _stroke; // free drawing in progress (canvas units)

  FarmLayoutController get _ctl => ref.read(farmLayoutProvider(widget.farmId).notifier);

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    try {
      final ok = await _ctl.save();
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ok ? l.saved : l.layoutConflict)));
      if (ok) setState(() => _edit = false);
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }

  Future<void> _add() async {
    final l = AppLocalizations.of(context);
    final s = ref.read(farmLayoutProvider(widget.farmId)).value;
    if (s == null) return;
    final kind = _field != null ? 'plots' : (_block != null ? 'fields' : 'blocks');
    final choice = await showModalBottomSheet<String>(
      context: context,
      builder: (sheetCtx) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              key: const Key('add-area'),
              leading: const Icon(Icons.crop_square),
              title: Text(switch (kind) {
                'plots' => l.addPlot,
                'fields' => l.addField,
                _ => l.addBlock,
              }),
              onTap: () => Navigator.pop(sheetCtx, kind),
            ),
            ListTile(
              key: const Key('add-feature'),
              leading: const Icon(Icons.water_drop_outlined),
              title: Text(l.addFeature),
              onTap: () => Navigator.pop(sheetCtx, 'features'),
            ),
          ],
        ),
      ),
    );
    if (choice == null || !mounted) return;
    final res = await showDialog<Map<String, dynamic>>(
      context: context,
      builder: (_) => _NodeDialog(kind: choice, repo: ref.read(farmRepositoryProvider), unit: ref.read(orgAreaUnitProvider)),
    );
    if (res == null) return;
    final body = {
      ...res,
      ...switch (choice) {
        'blocks' || 'features' => {'farm_id': widget.farmId},
        'fields' => {'block_id': _block},
        _ => {'field_id': _field},
      },
      if (choice == 'features')
        'shape': [
          [s.base.canvas.width / 2, s.base.canvas.height / 2],
        ],
    };
    try {
      await _ctl.add(choice, body);
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }

  void _tap(List<Placed> shapes, Offset p, LayoutState s) {
    final hit = shapes.reversed.where((x) => polyContains(x.pts, p, radius: s.base.canvas.shortestSide * 0.02)).firstOrNull;
    final sel = shapes.where((x) => x.node.id == _selected).firstOrNull;
    if (_edit && sel != null && sel.kind != 'features' && (_tool == _Tool.addPoint || _tool == _Tool.removePoint)) {
      final tol = s.base.canvas.shortestSide * 0.025;
      final next = _tool == _Tool.addPoint ? insertVertex(sel.pts, snap(p, s.base.grid), tol) : removeVertex(sel.pts, p, tol);
      if (next != null) {
        _ctl.setShape(sel.node.id, next);
      } else if (_tool == _Tool.removePoint && sel.pts.length <= 3) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(AppLocalizations.of(context).minThreePoints)));
      }
      return;
    }
    if (_edit) {
      setState(() => _selected = hit?.node.id);
      return;
    }
    if (hit == null) return;
    switch (hit.kind) {
      case 'blocks':
        setState(() => _block = hit.node.id);
      case 'fields':
        setState(() => _field = hit.node.id);
      case 'plots':
        context.push('/farm/plot/${hit.node.id}?title=${Uri.encodeComponent(plotTitle(hit.node))}');
      default:
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(hit.node.name)));
    }
  }

  void _dragStart(List<Placed> shapes, Offset p, LayoutState s) {
    final sel = shapes.where((x) => x.node.id == _selected).firstOrNull;
    if (sel == null) return;
    if (_tool == _Tool.draw) {
      if (sel.kind != 'features') setState(() => _stroke = [p]);
      return;
    }
    if (_tool != _Tool.move) return;
    final tol = s.base.canvas.shortestSide * 0.025;
    _vertex = null;
    for (var i = 0; i < sel.pts.length; i++) {
      if ((sel.pts[i] - p).distance < tol) _vertex = i;
    }
    _last = p;
    _ctl.setShape(sel.node.id, sel.pts); // materialise auto shapes + one undo step
  }

  void _dragEnd(LayoutState s) {
    final stroke = _stroke;
    if (stroke == null) return;
    setState(() => _stroke = null);
    final unit = s.base.canvas.shortestSide;
    final pts = strokeToPolygon(stroke, unit * 0.01, unit * 0.005);
    if (pts == null || _selected == null) return;
    _ctl.setShape(_selected!, [for (final x in pts) snap(x, s.base.grid)]);
  }

  void _dragUpdate(Offset p, LayoutState s) {
    if (_stroke != null) {
      setState(() => _stroke = [..._stroke!, p]);
      return;
    }
    if (_tool != _Tool.move) return;
    final id = _selected;
    if (id == null || _last == null) return;
    final cur = s.edits[id];
    if (cur == null) return;
    final grid = s.base.grid;
    final List<Offset> next;
    if (_vertex != null) {
      next = [...cur]..[_vertex!] = snap(p, grid);
    } else {
      final d = snap(p - _last!, grid);
      if (d == Offset.zero) return;
      next = [for (final x in cur) x + d];
      _last = _last! + d;
    }
    _ctl.setShape(id, next, commit: false);
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(farmLayoutProvider(widget.farmId));
    final s = async.value;
    return Scaffold(
      appBar: AppBar(
        title: Text(s?.base.farm.name ?? l.farm),
        // The edit switch stays in the bar; undo/redo/save sit in a second row while editing, because on phones
        // (and with large text) all of them in one bar pushed the switch off-screen and edit mode could not be left.
        actions: [
          if (ref.watch(canProvider('structure.edit')))
            Tooltip(
              message: l.editLayout,
              child: Row(
                children: [
                  if (MediaQuery.sizeOf(context).width >= 600) Text(l.editLayout),
                  if (MediaQuery.sizeOf(context).width < 600) const Icon(Icons.edit_outlined),
                  Switch(
                    key: const Key('edit-layout'),
                    value: _edit,
                    onChanged: (v) {
                      if (!v) _ctl.discard();
                      setState(() => _edit = v);
                    },
                  ),
                ],
              ),
            ),
        ],
        bottom: !_edit
            ? null
            : PreferredSize(
                preferredSize: const Size.fromHeight(kToolbarHeight),
                child: Row(
                  children: [
                    IconButton(tooltip: l.undo, onPressed: s?.undo.isNotEmpty == true ? _ctl.undo : null, icon: const Icon(Icons.undo)),
                    IconButton(tooltip: l.redo, onPressed: s?.redo.isNotEmpty == true ? _ctl.redo : null, icon: const Icon(Icons.redo)),
                    Expanded(
                      child: SingleChildScrollView(
                        scrollDirection: Axis.horizontal,
                        child: Row(
                          children: [
                            for (final (t, icon, tip) in [
                              (_Tool.move, Icons.open_with, l.toolMove),
                              (_Tool.addPoint, Icons.add_circle_outline, l.toolAddPoint),
                              (_Tool.removePoint, Icons.remove_circle_outline, l.toolRemovePoint),
                              (_Tool.draw, Icons.gesture, l.toolDraw),
                            ])
                              IconButton(
                                key: Key('map-tool-${t.name}'),
                                tooltip: tip,
                                isSelected: _tool == t,
                                onPressed: () => setState(() => _tool = t),
                                icon: Icon(icon),
                              ),
                          ],
                        ),
                      ),
                    ),
                    Padding(
                      padding: const EdgeInsets.only(right: Tokens.sm),
                      child: FilledButton(key: const Key('layout-save'), onPressed: _save, child: Text(l.save)),
                    ),
                  ],
                ),
              ),
      ),
      floatingActionButton: !ref.watch(canProvider('structure.create'))
          ? null
          : FloatingActionButton.extended(heroTag: null, 
        key: const Key('map-add'),
        onPressed: _add,
        icon: const Icon(Icons.add),
        label: Text(l.add),
      ),
      body: switch (async) {
        AsyncValue(:final value?) => _body(value, l),
        AsyncError(:final error) => Center(child: Text(ApiException.from(error).message)),
        _ => const Center(child: CircularProgressIndicator()),
      },
    );
  }

  Widget _body(LayoutState s, AppLocalizations l) {
    final b = s.base;
    final shapes = placeShapes(s, blockId: _block, fieldId: _field);
    final crumbs = <(String, VoidCallback)>[
      (b.farm.name, () => setState(() => _block = _field = null)),
      if (_block != null) (b.blocks.firstWhere((x) => x.id == _block).name, () => setState(() => _field = null)),
      if (_field != null) (b.fields.firstWhere((x) => x.id == _field).name, () {}),
    ];
    final focus =
        shapes.where((x) => x.kind != 'features').map((x) => polyBounds(x.pts)).fold<Rect?>(null, (a, r) => a?.expandToInclude(r) ?? r) ??
        (Offset.zero & b.canvas);
    final scheme = Theme.of(context).colorScheme;
    return Column(
      children: [
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: Tokens.sm),
          child: Wrap(
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              for (final (i, (name, go)) in crumbs.indexed) ...[
                if (i > 0) const Icon(Icons.chevron_right),
                TextButton(onPressed: go, child: Text(name)),
              ],
            ],
          ),
        ),
        if (shapes.isEmpty)
          Expanded(
            child: Center(
              child: Padding(
                padding: const EdgeInsets.all(Tokens.lg),
                child: Text(l.mapEmpty, textAlign: TextAlign.center),
              ),
            ),
          )
        else
          Expanded(
            child: LayoutBuilder(
              builder: (context, box) {
                final view = Size(box.maxWidth, box.maxHeight);
                final pad = focus.shortestSide * 0.05;
                final fr = focus.inflate(pad);
                final scale = (view.width / fr.width) < (view.height / fr.height) ? view.width / fr.width : view.height / fr.height;
                Offset toCanvas(Offset local) => local / scale + fr.topLeft;
                return GestureDetector(
                  onTapUp: (d) => _tap(shapes, toCanvas(d.localPosition), s),
                  onPanStart: _edit ? (d) => _dragStart(shapes, toCanvas(d.localPosition), s) : null,
                  onPanUpdate: _edit
                      ? (d) => _dragUpdate(toCanvas(d.localPosition), ref.read(farmLayoutProvider(widget.farmId)).value!)
                      : null,
                  onPanEnd: _edit ? (_) => _dragEnd(ref.read(farmLayoutProvider(widget.farmId)).value!) : null,
                  child: CustomPaint(
                    key: const Key('farm-map'),
                    size: view,
                    painter: MapPainter(
                      shapes: shapes,
                      origin: fr.topLeft,
                      scale: scale,
                      scheme: scheme,
                      selected: _selected,
                      edit: _edit,
                      stroke: _stroke,
                      text: Theme.of(context).textTheme.bodyMedium!,
                      areaLabel: (m2) => _areaText(ref, context, m2),
                    ),
                  ),
                );
              },
            ),
          ),
        if (_edit)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: Tokens.sm),
            child: Text(
              _selected == null ? l.mapPickShape : switch (_tool) {
                _Tool.move => l.toolMoveHint,
                _Tool.addPoint => l.toolAddPointHint,
                _Tool.removePoint => l.toolRemovePointHint,
                _Tool.draw => l.toolDrawHint,
              },
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ),
        if (shapes.any((x) => x.auto))
          Padding(
            padding: const EdgeInsets.all(Tokens.sm),
            child: Text(l.autoLayoutNote, style: Theme.of(context).textTheme.bodySmall),
          ),
      ],
    );
  }
}

enum _Tool { move, addPoint, removePoint, draw }

class MapPainter extends CustomPainter {
  MapPainter({
    required this.shapes,
    required this.origin,
    required this.scale,
    required this.scheme,
    required this.text,
    this.selected,
    this.edit = false,
    this.stroke,
    this.areaLabel,
  });
  final List<Placed> shapes;
  final Offset origin;
  final double scale;
  final ColorScheme scheme;
  final TextStyle text;
  final String? selected;
  final bool edit;

  /// Free-hand outline being drawn (canvas units).
  final List<Offset>? stroke;

  /// m² → text in the org's unit (default: acres).
  final String Function(num m2)? areaLabel;

  @override
  void paint(Canvas canvas, Size size) {
    Offset t(Offset p) => (p - origin) * scale;
    for (final sh in shapes) {
      final pts = [for (final p in sh.pts) t(p)];
      final isSel = sh.node.id == selected;
      if (sh.kind == 'features' && pts.length == 1) {
        canvas.drawCircle(pts.first, 10, Paint()..color = scheme.tertiary);
        canvas.drawCircle(
          pts.first,
          10,
          Paint()
            ..style = PaintingStyle.stroke
            ..strokeWidth = isSel ? 3 : 1.5
            ..color = scheme.onSurface,
        );
        _label(canvas, sh.node.name, pts.first + const Offset(0, 14), center: true);
        continue;
      }
      final path = Path()..addPolygon(pts, true);
      final fill = switch (sh.kind) {
        'blocks' => scheme.primaryContainer,
        'fields' => scheme.secondaryContainer,
        'plots' => scheme.tertiaryContainer,
        _ => scheme.surfaceContainerHighest,
      };
      canvas.drawPath(path, Paint()..color = fill);
      final border = Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = isSel ? 3 : 1.5
        ..color = isSel ? scheme.primary : scheme.outline;
      if (sh.auto) {
        // auto-laid out: dashed-looking double border tells it is not drawn yet
        canvas.drawPath(path, border..strokeWidth = 1);
        canvas.drawPath(Path()..addPolygon([for (final p in pts) p], true), border);
      } else {
        canvas.drawPath(path, border);
      }
      final r = polyBounds(pts);
      final area = sh.node.areaM2;
      _label(
        canvas,
        sh.node.name +
            (area == null ? '' : '\n${areaLabel?.call(area) ?? '${(area / 4046.8564224).toStringAsFixed(2)} ac'}'),
        r.center,
        center: true,
        maxWidth: r.width - 8,
      );
      if (edit && isSel) {
        for (final p in pts) {
          canvas.drawCircle(p, 8, Paint()..color = scheme.primary);
        }
      }
    }
    final st = stroke;
    if (st != null && st.length > 1) {
      canvas.drawPath(
        Path()..addPolygon([for (final p in st) t(p)], false),
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = 3
          ..color = scheme.primary,
      );
    }
  }

  void _label(Canvas canvas, String s, Offset at, {bool center = false, double maxWidth = 200}) {
    if (maxWidth < 24) return;
    final tp = TextPainter(
      text: TextSpan(
        text: s,
        style: text.copyWith(color: scheme.onSurface),
      ),
      textAlign: TextAlign.center,
      textDirection: TextDirection.ltr,
      maxLines: 3,
      ellipsis: '…',
    )..layout(maxWidth: maxWidth);
    tp.paint(canvas, center ? at - Offset(tp.width / 2, tp.height / 2) : at);
  }

  @override
  bool shouldRepaint(MapPainter old) => true;
}

/// Create dialog for a block, field, plot or feature (name, code, area; feature type).
class _NodeDialog extends StatefulWidget {
  const _NodeDialog({required this.kind, required this.repo, required this.unit});
  final AreaUnit unit;
  final String kind;
  final FarmRepository repo;
  @override
  State<_NodeDialog> createState() => _NodeDialogState();
}

class _NodeDialogState extends State<_NodeDialog> {
  final _name = TextEditingController(), _code = TextEditingController(), _acres = TextEditingController();
  List<Map<String, dynamic>> _types = const [];
  String? _type;

  @override
  void initState() {
    super.initState();
    if (widget.kind == 'features') {
      widget.repo.lookups('feature_type').then((v) => mounted ? setState(() => _types = v) : null, onError: (_) {});
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final lang = Localizations.localeOf(context).languageCode;
    return AlertDialog(
      title: Text(switch (widget.kind) {
        'features' => l.addFeature,
        'plots' => l.addPlot,
        'fields' => l.addField,
        _ => l.addBlock,
      }),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            key: const Key('node-name'),
            controller: _name,
            decoration: InputDecoration(labelText: l.name),
            autofocus: true,
          ),
          if (widget.kind == 'features')
            DropdownButtonFormField<String>(
              isExpanded: true,
              key: const Key('node-type'),
              initialValue: _type,
              decoration: InputDecoration(labelText: l.featureType),
              items: [
                for (final t in _types)
                  DropdownMenuItem(
                    value: t['id'] as String,
                    child: Text(
                      ((t['labels'] as Map?)?[lang] ?? (t['labels'] as Map?)?['en'] ?? t['code']).toString(),
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
              ],
              onChanged: (v) => setState(() => _type = v),
            )
          else ...[
            TextField(
              key: const Key('node-code'),
              controller: _code,
              decoration: InputDecoration(labelText: l.code),
            ),
            TextField(
              key: const Key('node-area'),
              controller: _acres,
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              decoration: InputDecoration(labelText: l.areaIn(widget.unit.label(lang))),
            ),
          ],
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(context), child: Text(l.cancel)),
        FilledButton(
          key: const Key('node-save'),
          onPressed: () {
            if (_name.text.trim().isEmpty || (widget.kind == 'features' && _type == null)) return;
            final acres = double.tryParse(_acres.text.trim());
            Navigator.pop(context, {
              'name': _name.text.trim(),
              if (_code.text.trim().isNotEmpty) 'code': _code.text.trim(),
              if (acres != null && acres > 0) 'area_m2': widget.unit.toM2(acres),
              'type': ?_type,
            });
          },
          child: Text(l.save),
        ),
      ],
    );
  }
}

/// Area in the org's unit, e.g. "2.5 Acre" / "10 गुंठा".
String _areaText(WidgetRef ref, BuildContext context, num m2) {
  final u = ref.read(orgAreaUnitProvider);
  final lang = Localizations.localeOf(context).languageCode;
  final f = ref.read(orgFormatProvider).value ?? const OrgFormat();
  return f.area(m2, u.toBase, uiLocale: lang, unitLabel: u.label(lang));
}
