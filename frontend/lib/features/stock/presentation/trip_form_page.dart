import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:uuid/uuid.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth;
import '../../ledger/presentation/books_widgets.dart' show DateButton, ymd, rowsOf;
import '../data/trips_repository.dart';
import 'stock_forms.dart' show parseNum, showStockError;

/// Stock → Trips → New / edit a trip (M13-B4): own vehicle or hired transporter (+ vehicle number), driver, from /
/// to, planned date, freight and who pays it (money roles), the cargo temperature range (empty = the crops'
/// catalogue default) and notes. Opened from a sale (?sale=) it carries the sale's lines as loads and goes to the
/// buyer. New trips go through the Outbox (pops the trip id, or null when queued offline).
class TripFormPage extends ConsumerStatefulWidget {
  const TripFormPage({super.key, this.tripId, this.saleId});
  final String? tripId, saleId;

  @override
  ConsumerState<TripFormPage> createState() => _TripFormPageState();
}

class _TripFormPageState extends ConsumerState<TripFormPage> {
  final _vehicleNo = TextEditingController();
  final _from = TextEditingController();
  final _to = TextEditingController();
  final _freight = TextEditingController();
  final _tMin = TextEditingController();
  final _tMax = TextEditingController();
  final _notes = TextEditingController();
  List<Json> _vehicles = const [], _transporters = const [], _drivers = const [], _buyers = const [];
  List<Json> _saleLines = const [];
  bool _own = false;
  String? _vehicle, _transporter, _driver, _buyer, _error, _date;
  String _freightBy = 'farm';
  int _version = 0;
  bool _busy = true, _saving = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    for (final c in [_vehicleNo, _from, _to, _freight, _tMin, _tMax, _notes]) {
      c.dispose();
    }
    super.dispose();
  }

  String _n(Object? v) {
    if (v is! num) return '';
    return v == v.roundToDouble() ? '${v.toInt()}' : '$v';
  }

  Future<void> _load() async {
    final repo = ref.read(tripsRepositoryProvider);
    try {
      final opts = await Future.wait([
        repo.options('/v1/assets', {'sort': 'name'}),
        repo.options('/v1/parties', {'filter[kind]': 'transporter', 'sort': 'name'}),
        repo.options('/v1/people', {'sort': 'name'}),
        repo.options('/v1/parties', {'filter[kind]': 'buyer', 'sort': 'name'}),
      ]);
      Json? t, sale;
      if (widget.tripId != null) t = await repo.get(widget.tripId!);
      if (widget.saleId != null) sale = await repo.sale(widget.saleId!);
      if (!mounted) return;
      setState(() {
        _vehicles = opts[0];
        _transporters = opts[1];
        _drivers = opts[2];
        _buyers = opts[3];
        if (t != null) {
          _version = (t['version'] as num?)?.toInt() ?? 1;
          _vehicle = t['vehicle_id'] as String?;
          _own = _vehicle != null;
          _transporter = t['transporter_id'] as String?;
          _vehicleNo.text = '${t['vehicle_no'] ?? ''}';
          _driver = t['driver_id'] as String?;
          _from.text = '${t['from_text'] ?? ''}';
          _to.text = '${t['to_text'] ?? ''}';
          if (t['to_type'] == 'party') _buyer = t['to_id'] as String?;
          _date = '${t['planned_at'] ?? ''}'.split('T').first;
          _freight.text = _n(t['freight']);
          _freightBy = t['freight_by'] as String? ?? 'farm';
          if (t['temp_source'] == 'trip') {
            _tMin.text = _n(t['temp_min']);
            _tMax.text = _n(t['temp_max']);
          }
          _notes.text = '${t['notes'] ?? ''}';
        }
        if (sale != null) {
          _saleLines = rowsOf(sale['lines']);
          _buyer = sale['party_id'] as String?;
          if (_buyer != null && !_buyers.any((b) => b['id'] == _buyer)) {
            _buyers = [
              ..._buyers,
              {'id': _buyer, 'name': sale['party_name'] ?? ''},
            ];
          }
        }
        _busy = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _busy = false);
      showStockError(context, e);
    }
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    final tMin = parseNum(_tMin.text), tMax = parseNum(_tMax.text);
    if ((_tMin.text.trim().isNotEmpty && tMin == null) || (_tMax.text.trim().isNotEmpty && tMax == null)) {
      setState(() => _error = l.trip_badRange);
      return;
    }
    if (tMin != null && tMax != null && tMax < tMin) {
      setState(() => _error = l.trip_badRange);
      return;
    }
    final seeMoney = ref.read(seeMoneyProvider);
    final freight = parseNum(_freight.text);
    final today = ymd(DateTime.now());
    final body = <String, dynamic>{
      'vehicle_id': _own ? _vehicle : null,
      'transporter_id': _own ? null : _transporter,
      'vehicle_no': _own ? '' : _vehicleNo.text.trim(),
      'driver_id': _driver,
      'from_text': _from.text.trim(),
      'to_type': _buyer == null ? null : 'party',
      'to_id': _buyer,
      'to_text': _to.text.trim(),
      if (_date != null && _date != today)
        'planned_at': DateTime.parse('${_date}T09:00:00').toUtc().toIso8601String()
      else if (widget.tripId == null)
        'planned_at': DateTime.now().toUtc().toIso8601String(),
      if (seeMoney) ...{'freight': freight, 'freight_by': _freightBy},
      if (_tMin.text.trim().isNotEmpty || _tMax.text.trim().isNotEmpty || widget.tripId != null) ...{
        'temp_min': tMin,
        'temp_max': tMax,
      },
      'notes': _notes.text.trim(),
    };
    setState(() {
      _saving = true;
      _error = null;
    });
    final repo = ref.read(tripsRepositoryProvider);
    try {
      if (widget.tripId != null) {
        await repo.update(widget.tripId!, {...body, 'version': _version});
        if (mounted) Navigator.of(context).pop(widget.tripId);
        return;
      }
      final id = const Uuid().v7();
      final row = await repo.create(id, {
        ...body,
        'loads': [
          for (final x in _saleLines) {'ref_type': 'sale_line', 'ref_id': x['id']},
        ],
      });
      if (!mounted) return;
      if (row == null) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
      Navigator.of(context).pop(row == null ? null : id);
    } catch (e) {
      if (mounted) showStockError(context, e);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  DropdownMenuItem<String?> _opt(Json x) => DropdownMenuItem(
    value: x['id'] as String,
    child: Text('${x['name'] ?? ''}', overflow: TextOverflow.ellipsis),
  );

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final seeMoney = ref.watch(seeMoneyProvider);
    return Scaffold(
      appBar: AppBar(title: Text(widget.tripId == null ? l.trip_new : l.trip_edit)),
      body: _busy
          ? const Center(child: CircularProgressIndicator())
          : ContentWidth(
              child: ListView(
                key: const Key('trip-form'),
                padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.sm, Tokens.md, 96),
                children: [
                  SegmentedButton<bool>(
                    key: const Key('trip-own'),
                    segments: [
                      ButtonSegment(
                        value: false,
                        icon: const Icon(Icons.handshake_outlined),
                        label: Text(l.trip_hired),
                      ),
                      ButtonSegment(
                        value: true,
                        icon: const Icon(Icons.local_shipping_outlined),
                        label: Text(l.trip_own),
                      ),
                    ],
                    selected: {_own},
                    onSelectionChanged: (s) => setState(() => _own = s.first),
                  ),
                  const SizedBox(height: Tokens.sm),
                  if (_own)
                    DropdownButtonFormField<String?>(
                      key: const Key('trip-vehicle'),
                      initialValue: _vehicles.any((v) => v['id'] == _vehicle) ? _vehicle : null,
                      isExpanded: true,
                      decoration: InputDecoration(labelText: l.trip_vehicle),
                      items: [
                        DropdownMenuItem(value: null, child: Text(l.none)),
                        for (final v in _vehicles) _opt(v),
                      ],
                      onChanged: (v) => setState(() => _vehicle = v),
                    )
                  else ...[
                    DropdownButtonFormField<String?>(
                      key: const Key('trip-transporter'),
                      initialValue: _transporters.any((v) => v['id'] == _transporter) ? _transporter : null,
                      isExpanded: true,
                      decoration: InputDecoration(labelText: l.partyKind_transporter),
                      items: [
                        DropdownMenuItem(value: null, child: Text(l.none)),
                        for (final v in _transporters) _opt(v),
                      ],
                      onChanged: (v) => setState(() => _transporter = v),
                    ),
                    TextField(
                      key: const Key('trip-vehicle-no'),
                      controller: _vehicleNo,
                      maxLength: 20,
                      textCapitalization: TextCapitalization.characters,
                      decoration: InputDecoration(labelText: l.vehicleNo),
                    ),
                  ],
                  DropdownButtonFormField<String?>(
                    key: const Key('trip-driver'),
                    initialValue: _drivers.any((v) => v['id'] == _driver) ? _driver : null,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.trip_driver),
                    items: [
                      DropdownMenuItem(value: null, child: Text(l.none)),
                      for (final v in _drivers) _opt(v),
                    ],
                    onChanged: (v) => setState(() => _driver = v),
                  ),
                  TextField(
                    key: const Key('trip-from'),
                    controller: _from,
                    maxLength: 200,
                    decoration: InputDecoration(labelText: l.trip_from),
                  ),
                  DropdownButtonFormField<String?>(
                    key: const Key('trip-buyer'),
                    initialValue: _buyers.any((v) => v['id'] == _buyer) ? _buyer : null,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.trip_toParty),
                    items: [
                      DropdownMenuItem(value: null, child: Text(l.none)),
                      for (final v in _buyers) _opt(v),
                    ],
                    onChanged: (v) => setState(() => _buyer = v),
                  ),
                  TextField(
                    key: const Key('trip-to'),
                    controller: _to,
                    maxLength: 200,
                    decoration: InputDecoration(labelText: l.trip_to),
                  ),
                  Align(
                    alignment: AlignmentDirectional.centerStart,
                    child: DateButton(
                      key: const Key('trip-date'),
                      label: l.trip_plannedOn,
                      value: _date ?? ymd(DateTime.now()),
                      onPicked: (d) => setState(() => _date = d),
                    ),
                  ),
                  const SizedBox(height: Tokens.sm),
                  if (seeMoney) ...[
                    TextField(
                      key: const Key('trip-freight'),
                      controller: _freight,
                      keyboardType: const TextInputType.numberWithOptions(decimal: true),
                      decoration: InputDecoration(labelText: l.freight),
                    ),
                    DropdownButtonFormField<String>(
                      initialValue: _freightBy,
                      isExpanded: true,
                      decoration: InputDecoration(labelText: l.freightPaidBy),
                      items: [
                        DropdownMenuItem(value: 'farm', child: Text(l.farm)),
                        DropdownMenuItem(value: 'buyer', child: Text(l.buyer)),
                      ],
                      onChanged: (v) => setState(() => _freightBy = v ?? _freightBy),
                    ),
                  ],
                  const SizedBox(height: Tokens.sm),
                  Text(l.trip_coldRange, style: Theme.of(context).textTheme.titleSmall),
                  Text(l.trip_coldRangeHint, style: Theme.of(context).textTheme.bodySmall),
                  Wrap(
                    spacing: Tokens.sm,
                    children: [
                      SizedBox(
                        width: 130,
                        child: TextField(
                          key: const Key('trip-tmin'),
                          controller: _tMin,
                          keyboardType: const TextInputType.numberWithOptions(decimal: true, signed: true),
                          decoration: InputDecoration(labelText: l.trip_tMin),
                        ),
                      ),
                      SizedBox(
                        width: 130,
                        child: TextField(
                          key: const Key('trip-tmax'),
                          controller: _tMax,
                          keyboardType: const TextInputType.numberWithOptions(decimal: true, signed: true),
                          decoration: InputDecoration(labelText: l.trip_tMax),
                        ),
                      ),
                    ],
                  ),
                  if (_saleLines.isNotEmpty) ...[
                    const SizedBox(height: Tokens.sm),
                    Text(l.trip_loads, style: Theme.of(context).textTheme.titleSmall),
                    for (final x in _saleLines)
                      ListTile(
                        contentPadding: EdgeInsets.zero,
                        leading: const Icon(Icons.inventory_outlined),
                        title: Text('${x['lot_code']} · ${_n(x['qty'])} ${x['unit'] ?? ''}'),
                        subtitle: x['crop_name'] == null ? null : Text('${x['crop_name']}'),
                      ),
                  ],
                  TextField(
                    controller: _notes,
                    maxLength: 2000,
                    decoration: InputDecoration(labelText: l.notesNoNames),
                  ),
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: Tokens.sm),
                      child: Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                    ),
                  const SizedBox(height: Tokens.md),
                  Align(
                    alignment: AlignmentDirectional.centerEnd,
                    child: FilledButton(
                      key: const Key('trip-save'),
                      onPressed: _saving ? null : _save,
                      child: Text(l.save),
                    ),
                  ),
                ],
              ),
            ),
    );
  }
}
