# SteamKöprü

**Steam üzerinden arkadaşınla port paylaş.** Port yönlendirme, modem ayarı, VPN ya da sabit IP gerekmez.

SteamKöprü, bilgisayarındaki bir portu (ör. Minecraft sunucusu, Valheim dünyası, yerel bir web sunucusu) Steam'in P2P ağı üzerinden arkadaşının bilgisayarına taşır. Arkadaşın oyunda sadece `localhost:<port>` adresine bağlanır, gerisini Steam halleder.

## Özellikler

- **Her SteamKöprü bir sunucudur:** arkadaşın senin SteamID'ne bağlanınca paylaştığın oyunun portlarını kendiliğinden alır. Sesli sohbet odası da aynı sunucunun bir parçasıdır: sen açarsın ya da kapatırsın; açıksa bağlı olanlar katılabilir, değilse "sesli sohbet odası açık değil" yazar.
- **Sunucum:** oyununu seçip paylaşırsın (çalışan oyunları kendisi bulur, Minecraft Java'nın LAN'a açılan dünyası dahil), sesli odanı açarsın. Bağlı kişiler listede görünür: ping, bağlantı türü (doğrudan P2P ya da Steam rölesi ve hangi şehir), tek tıkla **Arkadaş ekle**, **At**, ses seviyesi ve engelleme.
- **Arkadaşa bağlan:** SteamKöprü'sü açık arkadaşlar **Bağlan** düğmesiyle listelenir. Bağlanınca oyunda yazacağın adres, sunucudakiler ve sesli odanın durumu görünür.
- **Sunucu sohbeti sekmesi:** her sunucunun her zaman açık bir yazılı sohbeti var; sesli sohbet de aynı yerden açılıp kapatılır (ya da arkadaşının sunucusunda katılınır).
- **Sesli sohbet:** Windows mikrofonuyla, ses algılama ya da bas-konuş, mikrofonu/sesi kapatma, konuşanın yanında yanan gösterge. Ses algılama ya da bas-konuş (fare yan tuşları dahil), mikrofonu ve sesi kapatma, konuşanın yanında yanan gösterge, kişi başına ses seviyesi (hatırlanır).
- **Ses ayarları:** mikrofon (Steam'in mikrofonu ya da istediğin Windows mikrofonu) ve hoparlör seçimi, mikrofon/hoparlör seviyesi, ses algılama eşiği, seviye göstergeli mikrofon testi (kendi sesini duyarsın).
- **Doğrudan davet:** arkadaşının SteamKöprü'sü açıksa davet doğrudan ekranına düşer, **Katıl**'a basması yeter. Kapalıysa davet bağlantısı (`steamkopru://oyun/<SteamID>`, `steamkopru://oda/<SteamID>`) Steam sohbetinden gönderilir.
- **Arkadaş listesi:** dar, tek satırlık, **☰** düğmesiyle gizlenip gösterilebilir. Yeşil nokta SteamKöprü'nün açık olduğunu, simgeler oyun paylaşımını ve açık sesli odayı gösterir. **Arkadaş ekle** doğrudan Steam'i açar.
- **TCP, UDP ve TCP+UDP**, port aralıkları (`2456-2458`) ve birden fazla port
- **Erişim kontrolü:** sadece arkadaşlar, her bağlantıda onay, kalıcı izin listesi, sunucudan atma, engelleme
- **Bağlantı paneli**, **otomatik güncelleme** (GitHub), **sistem tepsisi** ve **masaüstü bildirimleri**

## Gereksinimler

- Windows 10 / 11 (64-bit)
- Çalışan ve giriş yapılmış bir **Steam** istemcisi (her iki tarafta da)

## Kullanım

### Oyun paylaşmak

1. Oyununda dünyayı / sunucuyu başlat (ör. Minecraft'ta "LAN'a aç").
2. **Sunucum** sekmesinde oyun listenin en üstünde "bulundu" olarak çıkar. Çıkmazsa listeden seç ya da portu yaz.
3. **Paylaşımı başlat**'a bas. İstersen **Arkadaş davet et** ile davet gönder.

### Arkadaşına bağlanmak

1. **Arkadaşa bağlan** sekmesinde arkadaşının yanındaki **Bağlan**'a bas (ya da soldaki listede adına tıklayıp **Sunucusuna bağlan**'ı seç, veya davet bağlantısını yapıştır).
2. Oyunda ekranda yazan adrese bağlan (ör. `localhost:25565`). Arkadaşın paylaşımı sonradan başlatırsa adres kendiliğinden çıkar.

### Sesli sohbet

**Sunucu sohbeti** sekmesinde yazışırsın; **Sesli sohbeti aç** ile kendi sesli odanı açarsın. Bağlı olduğun arkadaşının sesli sohbeti açıksa **Sesli sohbete katıl** düğmesi çıkar. Odaya girince ses kendiliğinden açılır. Mikrofon, hoparlör, test ve bas-konuş **Ayarlar > Ses**'te.

## Kaynaktan derleme

Gerekenler: [Go](https://go.dev/) 1.27+, [LLVM/Clang](https://llvm.org/) (Fyne için CGO), Python 3 ve Git Bash.

```sh
sh build.sh
```

Çıktı `SteamKopru.exe` olarak oluşur. Çalışması için aynı klasörde şu dosyalar bulunmalıdır:

- `steam_api64.dll` — [Steamworks SDK](https://partner.steamgames.com/downloads/list)'dan alınır
- `steam_appid.txt` — içinde `480` yazar (Valve'ın herkese açık test uygulaması)

Simgeyi değiştirdiysen önce `go run ./tools/icongen` çalıştır.

## Yeni sürüm yayınlama (otomatik güncelleme)

Program açılışta GitHub'daki en son release'i denetler. Yeni sürüm varsa kullanıcıya sorar, onay verirse indirir, SHA-256 ile doğrular, kurar ve kendini yeniden başlatır.

1. `update.go` içindeki `appVersion` değerini artır (ör. `1.1.0`).
2. `sh build.sh` çalıştır. `SteamKopru.exe` ile birlikte `SteamKopru.exe.sha256` dosyası da oluşur.
3. GitHub'da `v1.1.0` etiketiyle bir **Release** oluştur (taslak ya da ön sürüm olmasın) ve **bu iki dosyayı aynı adlarla** ekle. Açıklama kısmına yazdıkların kullanıcıya "yenilikler" olarak gösterilir.

İki dosyadan biri eksikse güncelleme sunulmaz.

Testler:

```sh
go test ./...
SteamKopru.exe -selftest        # Steam üzerinden kendine tünel testi
SteamKopru.exe -selftest-voice  # rich presence, port tarama, mikrofon kaydı ve ses çıkışı (test sırasında konuş)
```

## Geliştirici

**Yusuf Özbaş** — [trxyazilim.com](https://trxyazilim.com)

## Lisans ve kullanım koşulları

Telif hakkı © 2026 Yusuf Özbaş. Tüm hakları saklıdır, aşağıdaki izinler hariç.

**Serbest olanlar:**

- Kaynak kodu incelemek, kullanmak, değiştirmek ve geliştirmek
- Projeyi fork'layıp üzerine yeni özellikler eklemek
- Değişikliklerini pull request olarak bu projeye göndermek

**Paylaşım şartı:** Bu yazılımı ya da ondan türetilen herhangi bir çalışmayı (değiştirilmiş sürümler, fork'lar, kodun bir kısmı, derlenmiş dosyalar) **paylaşırken, dağıtırken veya yayınlarken** aşağıdaki kaynak bilgisini açıkça ve görünür şekilde vermek **zorunludur**:

> Orijinal proje: SteamKöprü — Yusuf Özbaş ([trxyazilim.com](https://trxyazilim.com))

Bu bilgi README'de veya eşdeğer bir belgede ve varsa uygulama içindeki "Geliştirici / Hakkında" bölümünde yer almalıdır; kaldırılamaz ve değiştirilemez.

**Yasak olan:** Geliştiricinin adı kaynak olarak belirtilmeden paylaşmak, yazılımı kendi eseriymiş gibi sunmak, telif ve geliştirici bilgilerini silmek veya değiştirmek.

Yazılım "olduğu gibi" sunulur; kullanımından doğabilecek hiçbir zarardan geliştirici sorumlu tutulamaz.

---

*SteamKöprü, Valve Corporation ile bağlantılı değildir. Steam, Valve Corporation'ın ticari markasıdır.*
