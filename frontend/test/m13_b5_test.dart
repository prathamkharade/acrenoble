import 'package:app/features/records/presentation/damage_labels.dart';
import 'package:app/features/work/presentation/nursery_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/l10n/gen/app_localizations_en.dart';
import 'package:app/l10n/gen/app_localizations_hi.dart';
import 'package:flutter_test/flutter_test.dart';

// M13-B5 nursery & weather damage: the shared labels. The screens are in the screen matrix (responsive_test
// "Work: nursery", "Nursery page", "Incident page") and the Android e2e (sow, germinate, transplant; hail damage).
void main() {
  final AppLocalizations en = AppLocalizationsEn(), hi = AppLocalizationsHi();

  test('every nursery log kind, weather event and damage target has a label in both languages', () {
    for (final l in [en, hi]) {
      final kinds = {for (final k in nurseryLogKinds) nurseryKindLabel(l, k)};
      expect(kinds, hasLength(nurseryLogKinds.length), reason: 'labels are distinct');
      final events = {for (final k in weatherEvents) eventLabel(l, k)};
      expect(events, hasLength(weatherEvents.length));
      final targets = {for (final k in impactTargets) targetLabel(l, k)};
      expect(targets, hasLength(impactTargets.length));
    }
    expect(eventLabel(en, 'heavy_rain'), 'Heavy rain');
    expect(nurseryKindLabel(en, 'transplanted'), 'Transplanted');
  });

  test('a suggested weather incident maps to its event', () {
    expect(eventFromReasons(['gale', 'heat']), 'wind');
    expect(eventFromReasons(['heavy_rain']), 'heavy_rain');
    expect(eventFromReasons(['frost']), 'frost');
    expect(eventFromReasons(const []), isNull);
    expect(eventFromReasons(null), isNull);
  });

  test('rates and losses carry the numbers', () {
    expect(en.nursery_germinationPct('86'), 'Germination 86%');
    expect(en.nursery_survivalPct('93.02'), 'Survival 93.02%');
    expect(en.dmg_lost('2', 'quintal'), '2 quintal lost');
    expect(en.dmg_area('30'), '30% of the area');
  });
}
