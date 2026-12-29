package search

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// smallWords are the articles, pronouns, prepositions, conjunctions, question
// words, auxiliaries and negations that almost any paper holds, so that finding
// one in a title says nothing of what the paper is about. Words that also name a
// thing or a person in another language ("car", "van", "war", "us", "mia") are
// left out.
//
//nolint:misspell // words of other languages
var smallWords = func() map[string]bool {
	m := map[string]bool{}
	for _, list := range []string{
		// English
		`a an the this that these those
		 i me my myself we our ours ourselves you your yours yourself yourselves he him his himself she her hers herself it its itself they them their theirs themselves
		 someone somebody something anyone anybody anything everyone everybody everything each every either both all some any many much more less few fewer enough other others another such same own there
		 about above across after against along among around as at before behind below beneath beside besides between beyond by despite down during except for from in inside into like near of off on onto out outside over past per regarding since than through throughout to toward towards under until up upon versus with within without
		 and or but nor so yet if because although though while whereas whether unless then
		 who whom whose what which when where why how whatever whoever whichever whenever wherever however
		 am is are was were be been being have has had having do does did doing done would shall should can cannot could might must need ought
		 no not never none nobody nothing nowhere neither
		 s`,
		// German
		`der die das dem den des ein eine einem einen einer eines
		 ich mich mir du dich dir er ihn ihm sie es wir uns ihr euch ihnen sich selbst
		 mein meine meinem meinen meiner meines dein deine deinem deinen deiner deines seinem seinen seiner seines ihre ihrem ihren ihrer ihres unser unsere unserem unseren unserer unseres euer eurem euren eurer eures
		 dieser diese dieses diesem diesen jener jene jenes jenem jenen jeder jede jedes jedem jeden alle allem allen aller alles etwas jemand jemanden jemandem einige einigen mehrere viele vielen
		 ab am an auf aus außer außerhalb bei beim bezüglich bis durch entlang für gegen gegenüber gemäß hinter im in innerhalb ins laut mit nach neben ohne seit statt trotz über um unter vom von vor während wegen zu zum zur zwischen
		 und oder aber denn sondern weil dass daß ob wenn als obwohl damit sowie sowohl bevor nachdem sobald solange indem entweder
		 wer wen wem wessen wo woher wohin wann warum wieso weshalb wie welche welchem welchen welcher welches
		 bist ist sind seid sei wäre wären gewesen habe hast haben habt hatte hatten hätte hätten werde wird wirst werden wurde wurden würde würden worden kann kannst können könnte könnten konnte konnten muss muß müssen müsste musste mussten soll sollen sollte sollten darf dürfen durfte mag mögen möchte möchten wollen wollte
		 nicht nichts nie niemals niemand niemanden nein kein keine keinem keinen keiner keines weder noch`,
		// French
		`l le la les un une d du de des au aux
		 j je m me moi t te toi tu il elle on nous vous ils elles se soi lui leur leurs eux y en
		 mon ma ta tes sa ses notre nos votre c ce cet cette ces ceci cela ça celui celle ceux celles
		 tout toute tous toutes chaque quelque quelques plusieurs autre autres même mêmes
		 à après avant avec chez contre dans depuis derrière dès devant durant entre envers hors jusque jusqu malgré par parmi pour sans sauf selon sous sur
		 et ou mais donc ni si comme lorsque lorsqu puisque puisqu parce afin ainsi tandis
		 qui que qu quoi dont où quand combien pourquoi quel quelle quels quelles lequel laquelle lesquels lesquelles
		 suis es est êtes sont était étaient être soit serait sera seront avons avez ont avait avaient avoir peut peuvent pouvez pouvoir doit doivent devez veut veulent voulez
		 n ne non jamais aucun aucune rien`,
		// Spanish
		`el la los las lo un una unos unas al del
		 yo me mi mí conmigo tú tu te ti contigo él ella ello ellos nosotros nosotras vosotros vosotras usted ustedes nos os se le les sí consigo
		 su sus tus nuestro nuestra nuestros nuestras vuestro vuestra vuestros vuestras
		 este esta esto estos estas ese esa eso esos esas aquel aquella aquello aquellos aquellas
		 algo alguien algún alguno alguna algunos algunas todo toda todos todas cada otro otra otros otras mismo misma mismos mismas mucho mucha muchos muchas varios varias
		 a ante bajo con contra de desde durante en entre hacia hasta mediante para por según sobre tras
		 y e o u pero aunque porque pues mientras si que
		 qué quien quién quienes quiénes cual cuál cuales cuáles cuyo cuya como cómo cuando cuándo donde dónde adónde cuanto cuánto cuanta cuánta cuantos cuántos cuantas cuántas
		 ser soy eres es somos sois era eran fue fueron sido sea sean siendo estar estoy está estás están estamos estaba estaban he has ha hemos han haber había habían haya puede pueden puedo podría debe deben debo
		 no ni nunca jamás nada nadie ningún ninguno ninguna tampoco`,
		// Italian
		`il lo la i gli l le un uno una
		 del dello dell della dei degli delle al allo all alla agli alle dal dallo dall dalla dai dagli dalle nel nello nell nella nei negli nelle sul sullo sull sulla sui sugli sulle col
		 io tu lui lei noi voi loro me te sé mi ti ci vi si ne
		 mio miei mie tuo tua tuoi tue suo sua suoi nostro nostra nostri nostre vostro vostra vostri vostre
		 questo questa questi queste quest quello quella quelli quelle quel quei quegli quell ciò
		 qualcuno qualcosa qualche ogni ognuno tutto tutta tutti tutte altro altra altri altre stesso stessa stessi stesse alcuni alcune
		 a con contro d da di dopo durante entro fino fra in oltre per presso senza sopra sotto su tra verso
		 e ed o od ma però perché poiché mentre né se che anche oppure benché affinché quindi dunque
		 chi cui quale quali come quando quanto quanta quanti quante
		 è essere siamo siete erano sarà stata stati ho hai ha abbiamo avete hanno avere aveva avevano avrà può possono posso potrebbe deve devono devo dovrebbe vuole
		 non nessuno nessun nessuna niente nulla`,
		// Portuguese
		`o a os as um uma uns umas
		 ao aos à às do da dos das no na nos num numa dum duma pela pelas neste nesta nisto nesse nessa deste desta disto desse dessa disso dele dela deles delas nele nela
		 tu você vocês ele ela nós vós eles elas me mim te ti se si lhe lhes comigo consigo
		 meu minha meus minhas teu teus tuas seu sua seus suas nosso nossa nossos nossas
		 este esta isto estes estas esse essa isso esses essas aquele aquela aquilo aqueles aquelas
		 alguém algum alguma alguns algumas tudo todo toda todos todas cada outro outra outros outras mesmo mesma muito muita muitos muitas vários várias
		 ante após até com contra de desde durante em entre para perante por sem sob sobre
		 e ou mas mais porém pois porque embora enquanto se que
		 quem quê qual quais quando onde aonde como porquê quanto quanta quantos quantas
		 ser sou és é somos são era eram foram sido seja sejam está estão estou estar estava estavam ter tem têm tenho tinha tinham há haver havia pode podem posso deve devem devo
		 não nem nunca ninguém nenhum nenhuma`,
		// Dutch
		`de het een
		 ik mij me jij je jou u hij hem zij ze wij we ons jullie hun zich jouw uw onze deze dit die dat
		 iets iemand iedereen alles alle ieder iedere sommige andere anderen zelf er
		 aan achter af beneden bij binnen boven buiten gedurende in langs met na naar naast om omtrent onder op over sinds te tegen tegenover tijdens tot tussen uit vanaf volgens voor wegens zonder
		 en of maar want dus als omdat hoewel terwijl toen indien tenzij zodat voordat nadat
		 wie wiens wat welk welke wanneer waar waarom hoeveel
		 bent is zijn was geweest heb hebt heeft hebben had hadden wordt worden werd werden kan kunt kunnen kon konden mag mogen mocht moet moeten moest moesten zal zult zullen zou zouden wil wilt
		 niet niets geen nooit nee`,
		// And as they are typed without their accents
		`ausser gemass wahrend mussen konnen durfen mogen mochte mochten
		 apres derriere etre etes etait etaient meme memes
		 segun algun ningun jamas habia habian podria
		 perche poiche puo cio
		 apos alguem ninguem estao nao porem voce voces varios`,
	} {
		for _, w := range strings.Fields(list) {
			m[w] = true
		}
	}
	return m
}()

// small reports whether w lifts nothing: a small word, or a letter by itself. A
// Chinese character or a Korean syllable can be a whole word.
func small(w string) bool {
	r, n := utf8.DecodeRuneInString(w)
	if n == len(w) && unicode.IsLetter(r) && !unicode.In(r, unicode.Han, unicode.Hangul) {
		return true
	}
	return smallWords[strings.ToLower(w)]
}
