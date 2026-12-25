package appapi

import "testing"

func TestParseBookPackAlbumInfoKeepsInt64Precision(t *testing.T) {
	raw := `{
		"code": 0,
		"data": {
			"7662740074785672216": {
				"album_info": {
					"album_id": 7664482223499775000,
					"album_serial_count": 12,
					"album_series_ids": [
						7662740074785672216, 7672298640458681406, 7672728459017210904,
						7675686298060852248, 7677909743175748670, 7680507328730254398,
						7683080195288337470, 7686341083533413401, 7690531260254391358,
						7696032614020303934, 7710193298454875160
					],
					"series_in_album_order": 1
				},
				"expand_info": { "is_multi_season": 1 }
			}
		}
	}`
	pack, err := parseBookPackAlbumInfo(raw)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	info, ok := pack["7662740074785672216"]
	if !ok {
		t.Fatalf("缺少当前季条目: %v", pack)
	}
	if info.AlbumID != "7664482223499775000" {
		t.Errorf("album_id = %q，19 位精度丢了", info.AlbumID)
	}
	if info.AlbumSerialCount != 12 || info.SeriesInAlbumOrder != 1 || info.IsMultiSeason != 1 {
		t.Errorf("标量字段不对: %+v", info)
	}
	want := []string{
		"7662740074785672216", "7672298640458681406", "7672728459017210904",
		"7675686298060852248", "7677909743175748670", "7680507328730254398",
		"7683080195288337470", "7686341083533413401", "7690531260254391358",
		"7696032614020303934", "7710193298454875160",
	}
	if len(info.AlbumSeriesIDs) != len(want) {
		t.Fatalf("album_series_ids 数量 = %d，想要 %d", len(info.AlbumSeriesIDs), len(want))
	}
	for i, id := range want {
		if info.AlbumSeriesIDs[i] != id {
			t.Errorf("album_series_ids[%d] = %q，想要 %q（精度丢失或顺序错）", i, info.AlbumSeriesIDs[i], id)
		}
	}
}

func TestParseBookPackAlbumInfoErrorCode(t *testing.T) {
	if _, err := parseBookPackAlbumInfo(`{"code":200001,"message":"有字段不支持pack"}`); err == nil {
		t.Fatal("非 0 code 应当报错")
	}
}

func TestParseBookPackAlbumInfoEmptyData(t *testing.T) {
	pack, err := parseBookPackAlbumInfo(`{"code":0,"data":{}}`)
	if err != nil {
		t.Fatalf("空 data 不该报错: %v", err)
	}
	if len(pack) != 0 {
		t.Fatalf("pack 应为空，得到 %v", pack)
	}
}

func TestBookPackFieldsSeriesInvalidID(t *testing.T) {
	a := New()
	if _, err := a.BookPackFieldsSeries("", nil, ""); err == nil {
		t.Error("空 seriesID 应当报错")
	}
	if _, err := a.BookPackFieldsSeries("not-a-number", nil, ""); err == nil {
		t.Error("非数字 seriesID 应当报错")
	}
}
