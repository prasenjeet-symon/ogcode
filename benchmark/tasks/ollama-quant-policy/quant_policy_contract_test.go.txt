package create

import "testing"

// The import policy promotes precision-sensitive tensors instead of leaving
// them at the requested type: the first and last 1/8 of layers plus every
// third layer between them, and the token embedding when it doubles as the
// output projection. These cases pin the shared contract for an architecture
// whose policy has no dedicated test file of its own.
func TestImportPolicyPromotesSensitiveTensors(t *testing.T) {
	cohere := cohere2MoeImportTransform{numLayers: 40}

	tests := []struct {
		name     string
		policy   quantizePolicy
		tensor   string
		shape    []int32
		quantize string
		want     string
	}{
		{
			name:     "embedding promoted in the requested family",
			policy:   cohere,
			tensor:   "model.embed_tokens.weight",
			shape:    []int32{262144, 4096},
			quantize: "nvfp4",
			want:     "mxfp8",
		},
		{
			name:     "embedding too narrow for 8-bit stays at source precision",
			policy:   cohere,
			tensor:   "model.embed_tokens.weight",
			shape:    []int32{262144, 31},
			quantize: "nvfp4",
			want:     "",
		},
		{
			name:     "v_proj on an input-side layer is promoted",
			policy:   cohere,
			tensor:   "model.layers.0.self_attn.v_proj.weight",
			shape:    []int32{4096, 4096},
			quantize: "nvfp4",
			want:     "mxfp8",
		},
		{
			name:     "down_proj on a periodic layer is promoted",
			policy:   cohere,
			tensor:   "model.layers.10.mlp.down_proj.weight",
			shape:    []int32{4096, 4096},
			quantize: "nvfp4",
			want:     "mxfp8",
		},
		{
			name:     "down_proj between promotions keeps the requested type",
			policy:   cohere,
			tensor:   "model.layers.6.mlp.down_proj.weight",
			shape:    []int32{4096, 4096},
			quantize: "nvfp4",
			want:     "nvfp4",
		},
		{
			name:     "down_proj on an output-side layer is promoted",
			policy:   cohere,
			tensor:   "model.layers.39.mlp.down_proj.weight",
			shape:    []int32{4096, 4096},
			quantize: "nvfp4",
			want:     "mxfp8",
		},
		{
			name:     "routing gate stays at source precision",
			policy:   cohere,
			tensor:   "model.layers.6.mlp.gate.weight",
			shape:    []int32{64, 4096},
			quantize: "nvfp4",
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.policy.quantizationType(tt.tensor, tt.shape, tt.quantize)
			if got != tt.want {
				t.Fatalf("quantizationType(%q, %v, %q) = %q, want %q", tt.tensor, tt.shape, tt.quantize, got, tt.want)
			}
		})
	}
}
