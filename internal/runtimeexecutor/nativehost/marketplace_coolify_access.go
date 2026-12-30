package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// marketplaceAccessKeyPHP replaces one named API token of the root owner. The
// token belongs to the root team, like the installation's own API token.
const marketplaceAccessKeyPHP = `require '/var/www/html/vendor/autoload.php';
$app=require '/var/www/html/bootstrap/app.php';
$app->make(Illuminate\Contracts\Console\Kernel::class)->bootstrap();
try {
 $input=json_decode(stream_get_contents(STDIN),true,8,JSON_THROW_ON_ERROR);
 $root=App\Models\User::find(0);
 if (!$root || !$root->teams()->where('team_id',0)->wherePivot('role','owner')->exists()) {throw new RuntimeException('root');}
 $token=Illuminate\Support\Facades\DB::transaction(function() use ($root,$input) {
  $root->tokens()->where('name',$input['name'])->delete();
  return $root->createToken($input['name'],$input['abilities'],null,0)->plainTextToken;
 });
 $rows=$root->tokens()->where('name',$input['name'])->get();
 $row=$rows->first();
 if ($rows->count()!==1 || $row->abilities!==$input['abilities'] || (int)$row->team_id!==0 || $row->paused_at!==null) {throw new RuntimeException('grant');}
 echo json_encode(['token'=>$token,'abilities'=>$row->abilities],JSON_THROW_ON_ERROR);
} catch (Throwable $e) {fwrite(STDERR,"Marketplace access key was not issued\n");exit(1);}`

// MarketplaceAccess is the installed Marketplace on its verified loopback
// address, for the duration of one call.
type MarketplaceAccess struct {
	Client *http.Client
	Origin string
	// IssueKey replaces the API token of that name with one that carries
	// exactly these abilities.
	IssueKey func(ctx context.Context, name string, abilities []string) (string, error)
}

// WithMarketplaceAccess runs use against the installed Marketplace and
// withholds its result when the containers or the address changed meanwhile.
// It starts nothing and changes no installation custody.
func WithMarketplaceAccess(ctx context.Context, workspace string, d architecturev2renderer.MarketplaceCoolifyDocument, use func(MarketplaceAccess) error) error {
	before, err := ObserveMarketplaceContainerCustody(ctx, workspace, d)
	if err != nil {
		return err
	}
	o, _, err := existingMarketplace(ctx, workspace, d)
	if err != nil {
		return err
	}
	directory := filepath.Join(o.workspace, filepath.FromSlash(marketplaceDirectory))
	origin, err := o.endpoint(ctx, directory)
	if err != nil {
		return err
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: setupRoundTripper(func(request *http.Request) (*http.Response, error) {
			if request.URL.Scheme+"://"+request.URL.Host != origin || request.URL.User != nil {
				return nil, errors.New("Marketplace request left its admitted loopback endpoint")
			}
			return transport.RoundTrip(request)
		}),
	}
	issue := func(ctx context.Context, name string, abilities []string) (string, error) {
		input, err := json.Marshal(map[string]any{"name": name, "abilities": abilities})
		if err != nil {
			return "", err
		}
		raw, err := o.compose(ctx, directory, input, "exec", "-T", "coolify", "php", "-r", marketplaceAccessKeyPHP)
		if err != nil {
			return "", errors.New("Marketplace issued no access key")
		}
		defer clear(raw)
		var issued struct {
			Token     string   `json:"token"`
			Abilities []string `json:"abilities"`
		}
		if json.Unmarshal(raw, &issued) != nil || strings.TrimSpace(issued.Token) == "" || !slices.Equal(issued.Abilities, abilities) {
			return "", errors.New("Marketplace access key does not carry the requested abilities")
		}
		return issued.Token, nil
	}
	if err := use(MarketplaceAccess{Client: client, Origin: origin, IssueKey: issue}); err != nil {
		return err
	}
	after, err := ObserveMarketplaceContainerCustody(ctx, workspace, d)
	if err != nil {
		return err
	}
	current, err := o.endpoint(ctx, directory)
	if err != nil {
		return err
	}
	if current != origin || !maps.Equal(before, after) {
		return errors.New("Marketplace installation changed during the access")
	}
	return nil
}
