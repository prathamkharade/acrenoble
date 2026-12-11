// Package meterkind is the one list of meter kinds (manual and sensor). Each kind names the permission
// module that gates its meters and readings (water, energy, weather, assets, sensors) and whether its
// readings are a running counter (rolled up as deltas) or a level (min/avg/max). The meters.kind CHECK
// in the migrations must list the same keys (migration 0038 holds the current list).
package meterkind

type Kind struct {
	Module     string
	Cumulative bool
}

var Kinds = map[string]Kind{
	"electricity": {"energy", true}, "water_flow": {"water", true}, "water_level": {"water", false}, "fuel": {"energy", true},
	"rain": {"weather", false}, "soil_moisture": {"water", false}, "soil_temp": {"water", false}, "air_temp": {"weather", false},
	"humidity": {"weather", false}, "solar": {"energy", true}, "cold_store": {"energy", false}, "machine_hours": {"assets", true},
	"other": {"water", false},
	// M10 sensor kinds
	"soil_ec": {"water", false}, "soil_ph": {"water", false}, "soil_nutrient": {"water", false},
	"water_pressure": {"water", false}, "water_ec": {"water", false}, "water_ph": {"water", false},
	"wind": {"weather", false}, "solar_radiation": {"weather", false}, "leaf_wetness": {"weather", false},
	"co2": {"weather", false}, "power": {"energy", false},
	"trunk_diameter": {"sensors", false}, "pest_count": {"sensors", false}, "door": {"sensors", false}, "smoke": {"sensors", false},
	// M10b: valve/pump state (0 off, 1 on)
	"actuator": {"sensors", false},
	// M12-B5: livestock collars, milk meters, barn climate (migration 0032)
	"activity": {"livestock", false}, "rumination": {"livestock", false}, "milk_yield": {"livestock", false},
	"barn_temp": {"livestock", false}, "barn_humidity": {"livestock", false},
	// M13-B4: cold-chain logger on a trip (migration 0036)
	"cargo_temp": {"trips", false},
	// M13-B6: energy exported to the grid by a solar plant (migration 0038)
	"grid_export": {"energy", true},
}

// Livestock lists the kinds whose new readings re-run the livestock sensor alerts at once.
var Livestock = []string{"activity", "rumination", "barn_temp", "barn_humidity"}

// Module returns the permission module of a kind ("" when unknown).
func Module(kind string) string { return Kinds[kind].Module }
