import 'package:app/features/assets/presentation/bills.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/l10n/gen/app_localizations_en.dart';
import 'package:app/l10n/gen/app_localizations_hi.dart';
import 'package:flutter_test/flutter_test.dart';

// M13-B6 bills, solar savings, market prices: the shared labels. The screens are in the screen matrix
// (responsive_test "Assets: bills + bill form", "Asset page" solar card, "Stock: market prices + price form",
// "Market price import dialog", the sale form hint) and the Android e2e (bill, solar card, price, sale hint).
void main() {
  final AppLocalizations en = AppLocalizationsEn(), hi = AppLocalizationsHi();
  const reasons = ['solar_readings', 'tariff', 'export_meter', 'export_rate', 'asset_cost', 'useful_life'];

  test('every missing solar input has its own label in both languages', () {
    for (final l in [en, hi]) {
      final labels = {for (final k in reasons) solarMissingLabel(l, k)};
      expect(labels, hasLength(reasons.length));
      expect(labels.any(reasons.contains), isFalse, reason: 'no raw codes');
    }
  });

  test('messages carry their numbers', () {
    expect(en.eb_mismatch('330', '300', '10'), 'Billed 330 vs metered 300 kWh (10%)');
    expect(en.solar_payback('5', '60'), 'Pays for itself in 5 years (60 months)');
    expect(en.mp_hint('25', 'kg', 'Pune', '2026-12-09'), 'Market: 25 per kg at Pune (2026-12-09)');
    expect(en.mp_importDone('1', '1', '2'), '1 added, 1 updated, 2 rows skipped');
    expect(hi.mp_gapBelow('8'), contains('8%'));
  });
}
