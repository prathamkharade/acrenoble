import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mobile_scanner/mobile_scanner.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../data/harvest_repository.dart';

/// Finds the lot whose code is [code] (as a label's QR code carries it): the exact code, case and spaces
/// ignored, among the lot search results. Null = no such lot (or not visible to this member).
Future<Map<String, dynamic>?> findLotByCode(HarvestRepository repo, String code) async {
  final c = code.trim();
  if (c.isEmpty || c.length > 60) return null;
  final j = await repo.getJson('/v1/lots', {'q': c, 'limit': 20});
  for (final x in (j['items'] as List? ?? const []).cast<Map<String, dynamic>>()) {
    if ('${x['code']}'.toUpperCase() == c.toUpperCase()) return x;
  }
  return null;
}

/// In-app scanner for lot labels (M10c-B11, `mobile_scanner`): point the camera at a label's QR code and the
/// lot opens. The code can also be typed (no camera, permission refused, a worn label).
class LotScanPage extends ConsumerStatefulWidget {
  const LotScanPage({super.key, this.camera = true});

  /// False in widget tests (no camera plugin there): only the typed code.
  final bool camera;

  @override
  ConsumerState<LotScanPage> createState() => _LotScanPageState();
}

class _LotScanPageState extends ConsumerState<LotScanPage> {
  final _code = TextEditingController();
  late final MobileScannerController? _cam = widget.camera
      ? MobileScannerController(formats: const [BarcodeFormat.qrCode], detectionSpeed: DetectionSpeed.noDuplicates)
      : null;
  bool _busy = false;
  String? _miss;

  @override
  void dispose() {
    _code.dispose();
    _cam?.dispose();
    super.dispose();
  }

  Future<void> _open(String code) async {
    if (_busy || code.trim().isEmpty) return;
    setState(() {
      _busy = true;
      _miss = null;
    });
    try {
      final lot = await findLotByCode(ref.read(harvestRepositoryProvider), code);
      if (!mounted) return;
      if (lot == null) {
        setState(() => _miss = AppLocalizations.of(context).noLotWithCode(code.trim()));
      } else {
        context.pushReplacement('/settings/harvest/lot/${lot['id']}?code=${Uri.encodeComponent('${lot['code']}')}');
      }
    } catch (e) {
      if (mounted) setState(() => _miss = ApiException.from(e).message);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final cam = _cam;
    return Scaffold(
      appBar: AppBar(title: Text(l.scanLabel)),
      body: Column(
        children: [
          if (cam != null)
            Expanded(
              child: MobileScanner(
                key: const Key('lot-scanner'),
                controller: cam,
                onDetect: (c) {
                  final v = c.barcodes.map((b) => b.rawValue).whereType<String>().firstOrNull;
                  if (v != null) _open(v);
                },
                errorBuilder: (context, error) => Center(
                  child: Padding(
                    padding: const EdgeInsets.all(Tokens.lg),
                    child: Text(l.cameraUnavailable, textAlign: TextAlign.center),
                  ),
                ),
              ),
            ),
          Padding(
            padding: const EdgeInsets.all(Tokens.md),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (_miss != null)
                  Padding(
                    padding: const EdgeInsets.only(bottom: Tokens.sm),
                    child: Text(
                      _miss!,
                      key: const Key('lot-scan-miss'),
                      style: TextStyle(color: Theme.of(context).colorScheme.error),
                    ),
                  ),
                TextField(
                  key: const Key('lot-scan-code'),
                  controller: _code,
                  textCapitalization: TextCapitalization.characters,
                  textInputAction: TextInputAction.search,
                  decoration: InputDecoration(
                    labelText: l.orTypeLotCode,
                    suffixIcon: _busy
                        ? const Padding(padding: EdgeInsets.all(12), child: CircularProgressIndicator(strokeWidth: 2))
                        : IconButton(
                            key: const Key('lot-scan-go'),
                            tooltip: l.search,
                            icon: const Icon(Icons.arrow_forward),
                            onPressed: () => _open(_code.text),
                          ),
                  ),
                  onSubmitted: _open,
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}
