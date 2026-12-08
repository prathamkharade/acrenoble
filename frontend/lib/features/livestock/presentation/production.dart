import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../../work/application/work_controllers.dart';
import '../../work/data/work_repository.dart';
import 'livestock_specs.dart';

/// Production (M12-B3, RULES §16): milk / eggs / meat / wool / manure per animal or group, per day and session.
/// The server puts each day's saleable total of a group into one lot (sold through the usual sales); milk and eggs
/// inside a withdrawal are recorded as withheld and stay out of it.

const products = ['milk', 'eggs', 'meat', 'wool', 'manure'];
const sessions = ['am', 'pm', 'day'];

/// Units the server accepts per product (the first is the default).
const productUnits = {
  'milk': ['l', 'kg'],
  'eggs': ['pcs'],
  'meat': ['kg'],
  'wool': ['kg'],
  'manure': ['kg', 'quintal', 't'],
};

String productLabel(AppLocalizations l, String p) => switch (p) {
  'eggs' => l.prodEggs,
  'meat' => l.prodMeat,
  'wool' => l.prodWool,
  'manure' => l.prodManure,
  'animals' => l.animals,
  _ => l.prodMilk,
};

String sessionLabel(AppLocalizations l, String s) => switch (s) {
  'am' => l.sessionAm,
  'pm' => l.sessionPm,
  _ => l.sessionDay,
};

String _num(num v) =>
    v == v.roundToDouble() ? v.toInt().toString() : v.toStringAsFixed(2).replaceAll(RegExp(r'0$'), '');

/// Production of one animal or group, newest first (offline from the last copy); tap to change or delete.
class ProductionList extends ConsumerWidget {
  const ProductionList({super.key, required this.filter, required this.id});
  final String filter, id;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(livestockChildrenProvider(('production_records', filter, id, '-date')));
    final canEdit = ref.watch(canProvider('livestock.edit'));
    final err = Theme.of(context).colorScheme.error;
    return async.when(
      loading: () => const Padding(padding: EdgeInsets.all(Tokens.md), child: LinearProgressIndicator()),
      error: (e, _) => Text(ApiException.from(e).message),
      data: (rows) => rows.isEmpty
          ? Padding(padding: const EdgeInsets.all(Tokens.md), child: Text(l.noProduction))
          : Column(
              children: [
                for (final r in rows)
                  ListTile(
                    key: Key('prod-${r.id}'),
                    contentPadding: EdgeInsets.zero,
                    leading: Icon(r.json['product'] == 'eggs' ? Icons.egg_outlined : Icons.water_drop_outlined),
                    title: Text(
                      '${productLabel(l, '${r.json['product']}')} · ${_num(r.json['qty'] as num? ?? 0)} ${r.json['unit'] ?? ''}',
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                    ),
                    subtitle: Text(
                      [
                        '${r.json['date'] ?? ''} ${sessionLabel(l, '${r.json['session'] ?? 'day'}')}',
                        if (filter == 'group_id' && r.json['animal_tag'] != null) '${r.json['animal_tag']}',
                        if (r.json['rejected'] != null) '${l.rejectedLabel}: ${_num(r.json['rejected'] as num)}',
                        if (r.json['withheld'] == true) l.withheldNotSold,
                        if (r.json['lot_code'] != null) '${l.lot} ${r.json['lot_code']}',
                        if (r.pending) l.waitingToSync,
                      ].join(' · '),
                      style: r.json['withheld'] == true ? TextStyle(color: err) : null,
                    ),
                    trailing: canEdit && !r.pending ? const Icon(Icons.edit_outlined, size: 18) : null,
                    onTap: canEdit && !r.pending ? () => ProductionForms(ref, context).edit(r) : null,
                  ),
              ],
            ),
    );
  }
}

/// Record / change production and sell animals.
class ProductionForms {
  ProductionForms(this.ref, this.context);
  final WidgetRef ref;
  final BuildContext context;

  AppLocalizations get l => AppLocalizations.of(context);
  WorkRepository get _repo => ref.read(workRepositoryProvider);

  void _done() {
    ref.invalidate(livestockChildrenProvider);
    ref.invalidate(livestockRowProvider);
    ref.invalidate(groupAnimalsProvider);
    ref.invalidate(workListProvider('animals'));
    ref.invalidate(workListProvider('animal_groups'));
  }

  void _snack(String text) {
    if (context.mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  List<FieldSpec> _qtyFields() => [
    FieldSpec('qty', l.quantity, FieldKind.number, required: true, min: 0),
    FieldSpec('rejected', l.rejectedLabel, FieldKind.number, min: 0, helper: l.rejectedHelp),
    FieldSpec('fat', l.fatPct, FieldKind.number, min: 0, max: 20),
    FieldSpec('snf', l.snfPct, FieldKind.number, min: 0, max: 20),
    FieldSpec('notes', l.notesLabel, FieldKind.multiline),
  ];

  static Map<String, dynamic> _withQuality(Map<String, dynamic> body, [Map<String, dynamic> old = const {}]) {
    final b = {...body};
    final fat = b.remove('fat'), snf = b.remove('snf');
    if (!body.containsKey('fat') && !body.containsKey('snf')) return b;
    return {
      ...b,
      'quality': {...old, if (body.containsKey('fat')) 'fat': fat, if (body.containsKey('snf')) 'snf': snf}
        ..removeWhere((_, v) => v == null),
    };
  }

  /// One record for an animal or a whole group (a flock's eggs of the day, say).
  Future<bool> record({String? animalId, String? groupId, String product = 'milk'}) async {
    final body = await showRecordForm(
      context,
      title: l.recordProduction,
      fields: [
        FieldSpec(
          'product',
          l.productLabel,
          FieldKind.choice,
          required: true,
          options: [for (final p in products) (p, productLabel(l, p))],
        ),
        FieldSpec('date', l.date, FieldKind.date, required: true),
        FieldSpec(
          'session',
          l.sessionLabel,
          FieldKind.choice,
          required: true,
          options: [for (final s in sessions) (s, sessionLabel(l, s))],
        ),
        ..._qtyFields(),
      ],
      creating: true,
      initial: {'product': product, 'session': 'day', 'date': ymd(DateTime.now())},
      keyPrefix: 'prod-form',
    );
    if (body == null) return false;
    if (body['product'] == 'eggs' && body['qty'] is num && (body['qty'] as num) % 1 != 0) {
      _snack(l.eggsWhole);
      return false;
    }
    try {
      final r = await _repo.record('production_records', {
        ..._withQuality(body),
        'animal_id': ?animalId,
        'group_id': ?groupId,
      });
      _done();
      if (r.pending) _snack(l.waitingToSync);
      return true;
    } catch (e) {
      _snack(ApiException.from(e).message);
      return false;
    }
  }

  /// Change the quantities of a record or delete it (the day's lot follows; a lot already sold beyond the new
  /// total is refused by the server).
  Future<bool> edit(WorkRow r) async {
    final q = ((r.json['quality'] as Map?) ?? const {}).cast<String, dynamic>();
    final body = await showRecordForm(
      context,
      title: '${productLabel(l, '${r.json['product']}')} · ${r.json['date']}',
      fields: [
        FieldSpec(
          'session',
          l.sessionLabel,
          FieldKind.choice,
          required: true,
          options: [for (final s in sessions) (s, sessionLabel(l, s))],
        ),
        ..._qtyFields(),
      ],
      initial: {...r.json, 'fat': ?q['fat'], 'snf': ?q['snf']},
      canDelete: true,
      keyPrefix: 'prod-edit',
    );
    if (body == null || body.isEmpty) return false;
    try {
      if (body['_delete'] == true) {
        await _repo.delete('production_records', r.id);
      } else {
        await _repo.patch('production_records', r, _withQuality(body, q));
      }
      _done();
      return true;
    } catch (e) {
      _snack(ApiException.from(e).message);
      return false;
    }
  }

  /// Sell animals of a group as one sale: [ids] chosen animals, [all] every animal of the group on the farm, or
  /// (neither) a number of a flock kept as a count. A buyer and price per head make the sale and its lot.
  Future<bool> sell(String groupId, {Set<String>? ids, bool all = false}) async {
    final byCount = ids == null && !all;
    final api = ref.read(entityApiProvider);
    final body = await showRecordForm(
      context,
      title: l.sellAnimals,
      fields: [
        if (byCount) FieldSpec('count', l.countLabel, FieldKind.integer, required: true, min: 1),
        FieldSpec('date', l.date, FieldKind.date, required: true),
        FieldSpec(
          'party_id',
          l.buyer,
          FieldKind.ref,
          load: () => api.options('/v1/parties?sort=name&limit=200', (x) => x['name'] as String? ?? ''),
        ),
        FieldSpec('price', l.pricePerHead, FieldKind.number, required: true, min: 0),
        FieldSpec('invoice_no', l.invoiceNo, FieldKind.text),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'date': ymd(DateTime.now())},
      keyPrefix: 'sell-form',
    );
    if (body == null) return false;
    Future<Map<String, dynamic>?> send(String? reason) => _repo.animalSale(groupId, {
      ...body,
      if (ids != null) 'animal_ids': ids.toList(),
      if (all) 'all': true,
      'withdrawal_override': ?reason,
    });
    try {
      Map<String, dynamic>? res;
      try {
        res = await send(null);
      } catch (e) {
        final x = ApiException.from(e);
        if (x.code != 'meat_withdrawal' || !context.mounted) rethrow;
        final reason = await askWithdrawalReason(context, x.message);
        if (reason == null) return false;
        res = await send(reason);
      }
      _done();
      _snack(
        res == null
            ? l.waitingToSync
            : l.animalsSoldLot((res['changed'] as num?)?.toInt() ?? 0, '${res['lot_code'] ?? ''}'),
      );
      return true;
    } catch (e) {
      _snack(ApiException.from(e).message);
      return false;
    }
  }
}

/// A milking (or collection) session of one group: every animal of the group on one screen with a quantity each
/// (or one line for a flock kept as a count), saved in one request through the Outbox, so a session recorded in the
/// shed without signal syncs later, once. Opening a date + session that was recorded shows what was saved.
class ProductionSessionPage extends ConsumerStatefulWidget {
  const ProductionSessionPage({super.key, required this.groupId});
  final String groupId;
  @override
  ConsumerState<ProductionSessionPage> createState() => _ProductionSessionPageState();
}

class _ProductionSessionPageState extends ConsumerState<ProductionSessionPage> {
  String _date = ymd(DateTime.now());
  String _session = DateTime.now().hour < 12 ? 'am' : 'pm';
  String? _product;
  String? _unit;
  WorkRow? _group;
  List<WorkRow> _animals = [];
  final _qty = <String, TextEditingController>{}; // animal id, or '' for the whole group
  final _saved = <String, num>{};
  bool _loading = true, _saving = false;
  Object? _error;

  static const _whole = '';

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    for (final c in _qty.values) {
      c.dispose();
    }
    super.dispose();
  }

  WorkRepository get _repo => ref.read(workRepositoryProvider);

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final g = _group ?? await _repo.get('animal_groups', widget.groupId);
      _product ??= g.kind == 'flock' ? 'eggs' : 'milk';
      _unit ??= productUnits[_product]!.first;
      // every animal of the group on the farm, page by page (a herd of a few hundred is one or two pages)
      final animals = <WorkRow>[];
      String? cursor;
      do {
        final page = await _repo.list(
          'animals',
          ListQuery(
            sort: 'tag',
            limit: 200,
            filters: {'group_id': widget.groupId, 'status][in': 'active,dry,pregnant'},
          ),
          cursor,
        );
        animals.addAll(page.items.where((a) => !a.pending || a.json['group_id'] == widget.groupId));
        cursor = page.hasMore ? page.nextCursor : null;
      } while (cursor != null);
      final saved = await _repo.list(
        'production_records',
        ListQuery(
          limit: 200,
          filters: {'group_id': widget.groupId, 'date': _date, 'session': _session, 'product': _product!},
        ),
        null,
      );
      _saved.clear();
      for (final r in saved.items) {
        _saved[r.json['animal_id'] as String? ?? _whole] = r.json['qty'] as num? ?? 0;
      }
      if (!mounted) return;
      setState(() {
        _group = g;
        _animals = [
          for (final a in animals)
            if (_product != 'milk' || a.json['sex'] != 'm') a,
        ];
        for (final id in [_whole, for (final a in _animals) a.id]) {
          final c = _qty.putIfAbsent(id, TextEditingController.new);
          c.text = _saved[id] == null ? '' : _num(_saved[id]!);
        }
        _loading = false;
      });
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = e;
          _loading = false;
        });
      }
    }
  }

  num? _value(String id) => num.tryParse((_qty[id]?.text ?? '').trim().replaceAll(',', '.'));

  /// Milk, meat and wool per animal; eggs and manure are collected for the whole group (birds kept one by one too).
  bool get _perAnimal => _animals.isNotEmpty && !const {'eggs', 'manure'}.contains(_product);

  List<String> get _ids => _perAnimal ? [for (final a in _animals) a.id] : [_whole];

  num get _total => _ids.fold<num>(0, (s, id) => s + (_value(id) ?? 0));

  bool _withheld(WorkRow a) {
    final w = a.json['milk_withheld'];
    return (_product == 'milk' || _product == 'eggs') && w is String && w.compareTo(_date) >= 0;
  }

  Future<void> _pickDate() async {
    final now = DateTime.now();
    final d = await showDatePicker(
      context: context,
      initialDate: DateTime.tryParse(_date) ?? now,
      firstDate: DateTime(now.year - 2),
      lastDate: now,
    );
    if (d == null) return;
    _date = ymd(d);
    await _load();
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    final rows = <Map<String, dynamic>>[];
    for (final id in _ids) {
      final v = _value(id);
      final text = (_qty[id]?.text ?? '').trim();
      if (text.isEmpty) continue;
      if (v == null || v < 0 || (_product == 'eggs' && v % 1 != 0)) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.checkQuantities)));
        return;
      }
      rows.add({if (id == _whole) 'group_id': widget.groupId else 'animal_id': id, 'qty': v});
    }
    if (rows.isEmpty) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.checkQuantities)));
      return;
    }
    setState(() => _saving = true);
    try {
      final res = await _repo.productionBulk({
        'date': _date,
        'session': _session,
        'product': _product,
        'unit': _unit,
        'rows': rows,
      });
      ref.invalidate(livestockChildrenProvider);
      if (!mounted) return;
      final lots = (res?['lots'] as List?) ?? const [];
      final withheld = (res?['withheld'] as num?)?.toInt() ?? 0;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(
            res == null
                ? '${l.productionSaved(rows.length)} · ${l.waitingToSync}'
                : [
                    l.productionSaved(rows.length),
                    for (final x in lots) '${l.lot} ${(x as Map)['code']}',
                    if (withheld > 0) l.withheldCount(withheld),
                  ].join(' · '),
          ),
        ),
      );
      Navigator.of(context).maybePop();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
      }
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final err = Theme.of(context).colorScheme.error;
    return Scaffold(
      appBar: AppBar(title: Text(_group == null ? l.productionSession : '${l.productionSession} · ${_group!.title}')),
      bottomNavigationBar: _loading || _error != null
          ? null
          : Material(
              elevation: 3,
              color: Theme.of(context).colorScheme.surfaceContainer,
              child: SafeArea(
                top: false,
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.sm),
                  child: Row(
                    children: [
                      Expanded(
                        child: Text(
                          l.sessionTotal('${_num(_total)} ${_unit ?? ''}'),
                          key: const Key('session-total'),
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: Theme.of(context).textTheme.titleMedium,
                        ),
                      ),
                      const SizedBox(width: Tokens.sm),
                      FilledButton.icon(
                        key: const Key('session-save'),
                        onPressed: _saving ? null : _save,
                        icon: const Icon(Icons.check),
                        label: Text(l.save),
                      ),
                    ],
                  ),
                ),
              ),
            ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : _error != null
          ? ErrorState(message: ApiException.from(_error!).message, onRetry: _load)
          : ContentWidth(
              child: ListView(
                key: const Key('session-list'),
                padding: const EdgeInsets.all(Tokens.md),
                children: [
                  Wrap(
                    spacing: Tokens.sm,
                    runSpacing: Tokens.sm,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      OutlinedButton.icon(
                        key: const Key('session-date'),
                        onPressed: _pickDate,
                        icon: const Icon(Icons.event),
                        label: Text(_date),
                      ),
                      for (final s in sessions)
                        ChoiceChip(
                          key: Key('session-$s'),
                          label: Text(sessionLabel(l, s)),
                          selected: _session == s,
                          onSelected: (_) {
                            _session = s;
                            _load();
                          },
                        ),
                    ],
                  ),
                  const SizedBox(height: Tokens.sm),
                  Wrap(
                    spacing: Tokens.sm,
                    runSpacing: Tokens.sm,
                    children: [
                      for (final p in products)
                        ChoiceChip(
                          key: Key('product-$p'),
                          label: Text(productLabel(l, p)),
                          selected: _product == p,
                          onSelected: (_) {
                            _product = p;
                            _unit = productUnits[p]!.first;
                            _load();
                          },
                        ),
                      if (productUnits[_product]!.length > 1)
                        DropdownButton<String>(
                          key: const Key('session-unit'),
                          value: _unit,
                          items: [for (final u in productUnits[_product]!) DropdownMenuItem(value: u, child: Text(u))],
                          onChanged: (u) => setState(() => _unit = u),
                        ),
                    ],
                  ),
                  const SizedBox(height: Tokens.md),
                  if (!_perAnimal)
                    _QtyRow(
                      key: const Key('qty-row-group'),
                      fieldKey: const Key('qty-group'),
                      label: l.wholeGroup,
                      controller: _qty[_whole]!,
                      unit: _unit ?? '',
                      onChanged: () => setState(() {}),
                    )
                  else
                    for (final a in _animals)
                      _QtyRow(
                        key: Key('qty-row-${a.id}'),
                        fieldKey: Key('qty-${a.id}'),
                        label: [
                          a.json['tag'],
                          if ((a.json['name'] as String? ?? '').isNotEmpty) a.json['name'],
                        ].join(' '),
                        warning: _withheld(a) ? l.milkWithheldUntil('${a.json['milk_withheld']}') : null,
                        warningColor: err,
                        controller: _qty[a.id]!,
                        unit: _unit ?? '',
                        onChanged: () => setState(() {}),
                      ),
                ],
              ),
            ),
    );
  }
}

class _QtyRow extends StatelessWidget {
  const _QtyRow({
    super.key,
    required this.fieldKey,
    required this.label,
    required this.controller,
    required this.unit,
    required this.onChanged,
    this.warning,
    this.warningColor,
  });
  final Key fieldKey;
  final String label, unit;
  final String? warning;
  final Color? warningColor;
  final TextEditingController controller;
  final VoidCallback onChanged;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: Tokens.xs),
    child: Row(
      children: [
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(label, maxLines: 2, overflow: TextOverflow.ellipsis),
              if (warning != null)
                Text(
                  warning!,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(color: warningColor, fontWeight: FontWeight.w600),
                ),
            ],
          ),
        ),
        const SizedBox(width: Tokens.sm),
        SizedBox(
          width: 120,
          child: TextField(
            key: fieldKey,
            controller: controller,
            keyboardType: const TextInputType.numberWithOptions(decimal: true),
            textInputAction: TextInputAction.next,
            decoration: InputDecoration(suffixText: unit, isDense: true),
            onChanged: (_) => onChanged(),
          ),
        ),
      ],
    ),
  );
}
